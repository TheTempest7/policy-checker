package scanner

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"policy-checker/internal/models"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dslipak/pdf"
)

// maxTextBytes — потолок текста одного PDF на одну горутину.
// Защита от OOM: гигантский файл не раздувает память, а обрезается до 4 МБ текста.
const maxTextBytes = 4 << 20

var (
	// Даты ДД.ММ.ГГГГ. БЕЗ \b: в Go (RE2) \b — ASCII-граница, и дата после буквы
	// ("c09.12.2025г.") не находилась вообще. Границы заданы не-цифрой/не-точкой.
	dateRegex = regexp.MustCompile(`(^|[^\d.])(\d{2}\.\d{2}\.\d{4})([^\d.]|$)`)

	// Конец срока страхования: "с DD.MM.YYYY по DD.MM.YYYY" (пробелов может не быть)
	expiryPoRegex = regexp.MustCompile(`по\s*(\d{2}\.\d{2}\.\d{4})`)

	// Ищем ФИО в обычном виде: "Иванов Иван Иванович".
	// ВАЖНО: \b в Go (RE2) — ASCII-граница слова и с кириллицей НЕ работает,
	// поэтому граница задана явно: начало строки или не-кириллический символ слева.
	// Само ФИО — вторая группа подматча.
	fioNormalRegex = regexp.MustCompile(`(^|[^А-Яа-яЁё]|[а-яё])([А-ЯЁ][а-яё]{1,25}\s*[А-ЯЁ][а-яё]{1,25}\s*[А-ЯЁ][а-яё]{1,25})`)

	// Слипшийся текст PDF ("ОрловНиколайАлексеевич") раздвигаем по границе регистров
	nameSplitRegex = regexp.MustCompile(`([а-яё])([А-ЯЁ])`)

	// ФИО после маркера полиса — самый надёжный путь (в т.ч. для слипшегося текста)
	markerFioRegex = regexp.MustCompile(`(?i:страхователь|застрахованное\s*лицо|собственник|водитель)\s*:?\s*([А-ЯЁ][а-яё]{1,25}\s+[А-ЯЁ][а-яё]{1,25}\s+[А-ЯЁ][а-яё]{1,25})([^А-Яа-яЁё]|$)`)

	// Ищем ФИО заглавными буквами (КАПСОМ): "ИВАНОВ ИВАН ИВАНОВИЧ"
	fioUpperRegex = regexp.MustCompile(`(^|[^А-Яа-яЁё])([А-ЯЁ]{2,25}\s+[А-ЯЁ]{2,25}\s+[А-ЯЁ]{2,25})`)
)

// Основы слов из шапок полисов: текст склоняет слова ("Федерации", "Российской"),
// поэтому матч по основе-подстроке, а не по целой словарной форме.
var stopWords = []string{
	"полис", "страхов", "федераци", "российск", "обязательн", "гражданск",
	"ответственн", "владельц", "транспортн", "средств", "договор", "заявлени",
	"страховател", "выгодоприобретател", "застрахованн", "лицо", "обществ",
	"ограниченн", "закона", "подписан", "электронн", "подпись",
	// суммы прописью из шапок ("ДВАДЦАТЬ ОДНА ЦЕЛАЯ ... РУБЛЯ"):
	"размер", "стоимост", "целая", "целых", "сотых", "процент", "годовых",
	"миллион", "тысяч", "рубля", "рублей", "копеек", "примерн", "среднемесяч",
	// подписи полей, которые после раздвижения слипшегося текста выглядят как ФИО:
	"дата", "рождени", "номер", "сери", "срок", "действ", "выдан",
	"подразделени", "адрес", "телефон", "преми", "напечатал",
}

// ScanPolicies рекурсивно обходит корневую директорию и возвращает отсортированный
// список полисов ОСАГО, истекающих в заданном окне. Разбор файлов идёт параллельно
// ограниченным пулом горутин (см. ScanPoliciesWithProgress).
func ScanPolicies(cfg models.ScanConfig) ([]models.PolicyRecord, error) {
	return ScanPoliciesWithProgress(cfg, nil)
}

// ScanPoliciesWithProgress — тот же скан, но с коллбеком прогресса done/total.
// Коллбек вызывается из одной горутины-сборщика после каждого обработанного файла;
// UI сам ограничивает частоту обновлений (не чаще ~150 мс), чтобы не залить главный поток.
//
// Память ограничена тремя вещами:
//  1. Пул воркеров фиксированного размера (cfg.Workers или NumCPU, максимум 8):
//     одновременно в памяти живет текст не более чем workers файлов.
//  2. maxTextBytes на файл: текст PDF обрезается, а не читается целиком без лимита.
//  3. В канал результатов идут только найденные записи (маленькие структуры),
//     тексты PDF наружу не передаются и собираются GC сразу после разбора файла.
func ScanPoliciesWithProgress(cfg models.ScanConfig, progress func(done, total int)) ([]models.PolicyRecord, error) {
	// Фиксируем начало сегодняшнего дня (00:00:00), чтобы корректно считать целые дни
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	limitDate := today.AddDate(0, cfg.LookaheadMonths, cfg.LookaheadDays)

	targetSub := strings.TrimSpace(strings.ToLower(cfg.TargetSubfolder))

	// Шаг 1: собираем только пути (дешёвые строки), PDF пока не открываем.
	paths, err := collectPDFPaths(cfg.RootDir, targetSub)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, nil
	}

	// Шаг 2: размер пула. Сколько горутин — столько файлов одновременно в памяти.
	workers := cfg.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 8 {
			workers = 8
		}
	}
	if workers > len(paths) {
		workers = len(paths)
	}

	jobs := make(chan string, workers*2)
	// nil-результат = файл обработан, но полис не подошёл; так прогресс считается по файлам.
	results := make(chan *models.PolicyRecord, workers*2)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range jobs {
				rec, _ := parsePolicy(path, cfg, today, limitDate)
				results <- rec // rec может быть nil — сборщик учтёт файл в прогрессе
			}
		}()
	}

	// Шаг 3: одна горутина-сборщик владеет слайсом результатов (без локов и гонок).
	var collected []models.PolicyRecord
	collectorDone := make(chan struct{})
	go func() {
		defer close(collectorDone)
		done := 0
		for rec := range results {
			done++
			if rec != nil {
				collected = append(collected, *rec)
			}
			if progress != nil {
				progress(done, len(paths))
			}
		}
	}()

	// Шаг 4: раздаём пути воркерам и закрываем канал — воркеры дойдут до конца и выйдут.
	go func() {
		for _, p := range paths {
			jobs <- p
		}
		close(jobs)
	}()

	wg.Wait()      // все воркеры закончили
	close(results) // сборщик дочитает канал и закроется
	<-collectorDone

	// Сортируем итоговый список по возрастанию даты: сверху самые срочные продления
	sort.Slice(collected, func(i, j int) bool {
		return collected[i].ExpiryDate.Before(collected[j].ExpiryDate)
	})
	return collected, nil
}

// collectPDFPaths обходит дерево и собирает пути .pdf-файлов, проходящих фильтр папки.
func collectPDFPaths(root, targetSubLower string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // нет доступа к системной папке — пропускаем её
		}
		if d.IsDir() {
			return nil
		}
		if strings.ToLower(filepath.Ext(d.Name())) != ".pdf" {
			return nil
		}
		if targetSubLower != "" {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			if !hasTargetFolderInPath(rel, targetSubLower) {
				return nil
			}
		}
		paths = append(paths, path)
		return nil
	})
	return paths, err
}

// parsePolicy разбирает один PDF: маркер ОСАГО → дата окончания → все ФИО → запись.
// Возвращает nil, если файл не полис ОСАГО или дата вне окна продления.
func parsePolicy(path string, cfg models.ScanConfig, today, limitDate time.Time) (*models.PolicyRecord, bool) {
	root := cfg.RootDir
	text, err := extractWithTimeout(path, 10*time.Second, nil)
	if err != nil {
		return nil, false // поврежденный, зашифрованный или зависший PDF пропускаем
	}
	if !isOSAGO(strings.ToLower(text)) {
		return nil, false
	}

	expiryDate := findExpiryDate(text)
	if expiryDate.IsZero() {
		return nil, false
	}
	// Окно продления: верхняя граница всегда; нижняя — только если просроченные не нужны
	if !cfg.AllPolicies {
		if expiryDate.After(limitDate) {
			return nil, false
		}
		if !cfg.IncludeExpired && expiryDate.Before(today) {
			return nil, false
		}
	}

	names := extractClientNames(text)
	first := "ФИО не распознано в тексте"
	if len(names) > 0 {
		first = names[0]
	}

	relPath, err := filepath.Rel(root, path)
	if err != nil {
		relPath = path
	}
	return &models.PolicyRecord{
		ClientName:  first,
		ClientNames: names,
		FolderPath:  filepath.Dir(relPath),
		FileName:    filepath.Base(path),
		FullPath:    path,
		ExpiryDate:  expiryDate,
		DaysLeft:    int(expiryDate.Sub(today).Hours() / 24),
	}, true
}

// isOSAGO отсекает не-ОСАГО документы: ищем маркер "осаго" либо связку "полис"+"обязательн".
func isOSAGO(lowerText string) bool {
	return strings.Contains(lowerText, "осаго") ||
		(strings.Contains(lowerText, "полис") && strings.Contains(lowerText, "обязательн"))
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

// extractClientNames вытаскивает ВСЕ различные ФИО из текста полиса (порядок первого появления).
// В полисе их может быть несколько: страхователь, застрахованные лица, допущенные водители.
func extractClientNames(pdfText string) []string {
	cleanText := strings.Join(strings.Fields(pdfText), " ")
	// PDF может отдавать текст без пробелов — раздвигаем слипшиеся слова по границе регистров
	cleanText = nameSplitRegex.ReplaceAllString(cleanText, "$1 $2")

	seen := make(map[string]bool)
	var out []string
	push := func(match string) {
		key := strings.ToLower(match)
		if seen[key] || containsStopWord(match) {
			return
		}
		seen[key] = true
		out = append(out, match)
	}
	add := func(re *regexp.Regexp, group int) {
		for _, m := range re.FindAllStringSubmatch(cleanText, -1) {
			if len(out) >= 12 { // потолок: больше 12 людей в полисе не бывает
				return
			}
			push(m[group])
		}
	}

	add(markerFioRegex, 1) // сначала ФИО после маркеров полиса
	add(fioNormalRegex, 2) // затем общий поиск в обычном регистре
	add(fioUpperRegex, 2)  // затем КАПС
	return out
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

// errExtractTimeout — файл не отдал текст за отведённое время (битый PDF, цикл в библиотеке).
var errExtractTimeout = errors.New("extract timeout")

// extractWithTimeout защищает скан от зависших PDF: извлечение идёт в отдельной
// горутине, и если она не успела за d — файл пропускается, скан продолжается.
// Зависшая горутина библиотеки остаётся жить (убить её нельзя), но такие файлы
// единичны; пул воркеров при этом не блокируется.
func extractWithTimeout(path string, d time.Duration, trace func(string)) (string, error) {
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		t, err := extractTextFromPDF(path, trace)
		ch <- result{t, err}
	}()
	select {
	case r := <-ch:
		return r.text, r.err
	case <-time.After(d):
		return "", errExtractTimeout
	}
}

// extractTextFromPDF открывает PDF и вытаскивает текст, ограниченный maxTextBytes.
// Файл открываем сами и закрываем через defer: pdf.Open держит хендл вечно
// (на Windows файл оставался залоченным, а дескрипторы текли).
// trace (если не nil) печатает этапы — для cmd/debug видно, где именно завис файл.
func extractTextFromPDF(path string, trace func(string)) (string, error) {
	if trace != nil {
		trace("opening file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if trace != nil {
		trace("file opened, building reader")
	}
	r, err := pdf.NewReader(f, st.Size())
	if err != nil {
		return "", err
	}
	if trace != nil {
		trace(fmt.Sprintf("reader ok, pages=%d", r.NumPage()))
		trace("getting plain text")
	}
	plainTextReader, err := r.GetPlainText()
	if err != nil {
		return "", err
	}
	if trace != nil {
		trace("plain text ok, copying")
	}
	var buf bytes.Buffer
	// LimitReader: даже если PDF отдаст гигабайты текста, в память попадёт не больше 4 МБ
	if _, err := io.Copy(&buf, io.LimitReader(plainTextReader, maxTextBytes)); err != nil {
		return "", err
	}
	if trace != nil {
		trace(fmt.Sprintf("copy done, %d bytes", buf.Len()))
	}
	return buf.String(), nil
}

// findExpiryDate выбирает дату окончания действия полиса:
// 1) дата после "по" в конструкции "с ... по ..." (конец срока страхования);
// 2) иначе самая поздняя дата в окне сегодня±3 года (отсекает 2037 из чужих полей).
func findExpiryDate(text string) time.Time {
	now := time.Now()
	lo := now.AddDate(-3, 0, 0)
	hi := now.AddDate(3, 0, 0)
	inWindow := func(t time.Time) bool { return !t.Before(lo) && !t.After(hi) }

	var best time.Time
	for _, m := range expiryPoRegex.FindAllStringSubmatch(text, -1) {
		parsed, err := time.Parse("02.01.2006", m[1])
		if err != nil || !inWindow(parsed) {
			continue
		}
		if parsed.After(best) {
			best = parsed
		}
	}
	if !best.IsZero() {
		return best
	}
	return findMaxDate(text)
}

// findMaxDate — fallback: самая поздняя дата в окне сегодня±3 года.
func findMaxDate(text string) time.Time {
	now := time.Now()
	lo := now.AddDate(-3, 0, 0)
	hi := now.AddDate(3, 0, 0)
	var maxDate time.Time
	for _, m := range dateRegex.FindAllStringSubmatch(text, -1) {
		parsed, err := time.Parse("02.01.2006", m[2])
		if err != nil {
			continue
		}
		if parsed.Before(lo) || parsed.After(hi) {
			continue
		}
		if parsed.After(maxDate) {
			maxDate = parsed
		}
	}
	return maxDate
}