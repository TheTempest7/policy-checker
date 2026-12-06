package scanner

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"policy-checker/internal/models"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/dslipak/pdf"
	// Библиотека с улучшенной поддержкой кириллицы в PDF
	// "policy-parser/internal/models" // Проверь, что имя модуля совпадает с первой строкой в твоем go.mod
)

var (
	// Регулярное выражение для поиска дат формата ДД.ММ.ГГГГ (например, 25.01.2027)
	dateRegex = regexp.MustCompile(`\b(\d{2}\.\d{2}\.\d{4})\b`)

	// Ищем ФИО в обычном виде: "Иванов Иван Иванович"
	fioNormalRegex = regexp.MustCompile(`\b([А-ЯЁ][а-яё]{1,25}\s+[А-ЯЁ][а-яё]{1,25}\s+[А-ЯЁ][а-яё]{1,25})\b`)

	// Ищем ФИО заглавными буквами (КАПСОМ): "ИВАНОВ ИВАН ИВАНОВИЧ"
	fioUpperRegex = regexp.MustCompile(`\b([А-ЯЁ]{2,25}\s+[А-ЯЁ]{2,25}\s+[А-ЯЁ]{2,25})\b`)
)

// Список слов из шапок полисов, которые состоят из 3 слов с заглавной буквы, но не являются ФИО
var stopWords = []string{
	"полис", "страховой", "страхования", "федерация", "российская",
	"обязательного", "гражданской", "ответственности", "владельцев",
	"транспортных", "средств", "договор", "заявление", "страхователь",
	"выгодоприобретатель", "застрахованное", "лицо", "общество", "ограниченной",
}

// ScanPolicies рекурсивно обходит корневую директорию, фильтрует по вложенной папке (если задана)
// и возвращает отсортированный список истекающих полисов.
func ScanPolicies(cfg models.ScanConfig) ([]models.PolicyRecord, error) {
	var results []models.PolicyRecord

	// Фиксируем начало сегодняшнего дня (00:00:00), чтобы корректно считать целые дни
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	// Вычисляем крайнюю дату, до которой нужно проверять истечение полисов
	limitDate := today.AddDate(0, cfg.LookaheadMonths, cfg.LookaheadDays)

	// Нормализуем имя целевой вложенной папки (убираем пробелы и приводим к нижнему регистру)
	targetSub := strings.TrimSpace(strings.ToLower(cfg.TargetSubfolder))

	// WalkDir рекурсивно проходит по всем директориям и файлам внутри cfg.RootDir
	err := filepath.WalkDir(cfg.RootDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Если к какой-то системной папке нет доступа — просто пропускаем её
			return nil
		}

		// Директории пропускаем, WalkDir зайдет в них автоматически
		if d.IsDir() {
			return nil
		}

		// Проверяем расширение файла: работаем только с .pdf
		if strings.ToLower(filepath.Ext(d.Name())) != ".pdf" {
			return nil
		}

		// Получаем относительный путь от корневой директории (например: "Клиент1\2026\полис.pdf")
		relPath, err := filepath.Rel(cfg.RootDir, path)
		if err != nil {
			return nil
		}

		// Если пользователь указал конкретную вложенную папку (например, "2026"),
		// проверяем, есть ли эта папка в пути до текущего файла.
		if targetSub != "" && !hasTargetFolderInPath(relPath, targetSub) {
			return nil
		}

		// Извлекаем весь текст из PDF-файла
		text, err := extractTextFromPDF(path)
		if err != nil {
			return nil // Поврежденный или зашифрованный PDF пропускаем
		}

		// Проверяем наличие слова "полис" в любом регистре
		if !strings.Contains(strings.ToLower(text), "полис") {
			return nil
		}

		// Ищем самую позднюю дату в тексте документа (считаем её датой окончания действия)
		expiryDate := findMaxDate(text)
		if expiryDate.IsZero() {
			return nil
		}

		// Проверяем, попадает ли дата окончания в нужный диапазон:
		// не раньше сегодняшнего дня и не позже рассчитанной границы (limitDate)
		if !expiryDate.Before(today) && !expiryDate.After(limitDate) {
			// Всегда вытаскиваем ФИО строго из текста самого PDF
			clientName := extractClientNameFromPDF(text)
			daysLeft := int(expiryDate.Sub(today).Hours() / 24)

			results = append(results, models.PolicyRecord{
				ClientName: clientName,
				FolderPath: filepath.Dir(relPath),
				FileName:   d.Name(),
				ExpiryDate: expiryDate,
				DaysLeft:   daysLeft,
			})
		}

		return nil
	})

	// Сортируем итоговый список по возрастанию даты:
	// наверху окажутся клиенты, у которых полис заканчивается быстрее всего
	sort.Slice(results, func(i, j int) bool {
		return results[i].ExpiryDate.Before(results[j].ExpiryDate)
	})

	return results, err
}

// hasTargetFolderInPath проверяет, содержит ли путь к файлу целевую папку (например, "2026").
func hasTargetFolderInPath(relPath string, targetSubLower string) bool {
	dirOnly := filepath.Dir(relPath)
	parts := strings.Split(dirOnly, string(filepath.Separator))

	for _, part := range parts {
		if strings.ToLower(part) == targetSubLower {
			return true
		}
	}
	return false
}

// extractClientNameFromPDF ищет ФИО человека непосредственно внутри текста PDF-документа.
func extractClientNameFromPDF(pdfText string) string {
	// Заменяем все переносы строк и двойные пробелы на одиночный пробел
	cleanText := strings.Join(strings.Fields(pdfText), " ")

	// 1. Сначала ищем в обычном формате: "Иванов Иван Иванович"
	normalMatches := fioNormalRegex.FindAllString(cleanText, -1)
	for _, match := range normalMatches {
		if !containsStopWord(match) {
			return match
		}
	}

	// 2. Если не нашли, ищем в формате КАПС: "ИВАНОВ ИВАН ИВАНОВИЧ"
	upperMatches := fioUpperRegex.FindAllString(cleanText, -1)
	for _, match := range upperMatches {
		if !containsStopWord(match) {
			return match
		}
	}

	// Если в документе вообще не удалось распознать 3 слова ФИО
	return "ФИО не распознано в тексте"
}

// containsStopWord проверяет, не является ли найденная фраза заголовком документа вместо ФИО.
func containsStopWord(phrase string) bool {
	lowerPhrase := strings.ToLower(phrase)
	for _, stop := range stopWords {
		if strings.Contains(lowerPhrase, stop) {
			return true
		}
	}
	return false
}

// extractTextFromPDF открывает PDF-файл по указанному пути и вытаскивает из него весь текст в виде единой строки.
func extractTextFromPDF(path string) (string, error) {
	// Шаг 1: Открываем PDF-файл.
	// pdf.Open возвращает 2 значения:
	// - r (*pdf.Reader): объект для работы с содержимым PDF-документа
	// - err (error): ошибка, если файл не удалось открыть или он поврежден
	r, err := pdf.Open(path)
	if err != nil {
		return "", err
	}

	// Шаг 2: Получаем поток (io.Reader) со всем неформатированным текстом со всех страниц документа.
	// Метод GetPlainText() сам проходит по всем страницам PDF и склеивает текстовые блоки.
	plainTextReader, err := r.GetPlainText()
	if err != nil {
		return "", err
	}

	// Шаг 3: Создаем буфер в оперативной памяти, чтобы перекачать в него текст из потока.
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(plainTextReader); err != nil {
		return "", err
	}

	// Шаг 4: Преобразуем накопленные в буфере байты в обычную Go-строку (string) и возвращаем наружу.
	return buf.String(), nil
}

// findMaxDate находит все даты формата ДД.ММ.ГГГГ в тексте и возвращает самую позднюю.
func findMaxDate(text string) time.Time {
	matches := dateRegex.FindAllString(text, -1)
	var maxDate time.Time

	for _, m := range matches {
		parsed, err := time.Parse("02.01.2006", m)
		if err != nil {
			continue
		}
		// Отсекаем нерелевантные даты (например, даты рождения клиентов или старые договоры)
		if parsed.Year() < 2024 || parsed.Year() > 2040 {
			continue
		}
		if parsed.After(maxDate) {
			maxDate = parsed
		}
	}
	return maxDate
}
