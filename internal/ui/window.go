package ui

import (
	"fmt"
	"policy-checker/internal/models"
	"policy-checker/internal/scanner"
	"strconv"
	"strings"

	// "fyne.io/fyne"
	// "fyne.io/fyne/container"
	// "fyne.io/fyne/dialog"
	// "fyne.io/fyne/v2/widget"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	// "policy-parser/internal/models"  // Проверь, что имя модуля совпадает с первой строкой в твоем go.mod
	// "policy-parser/internal/scanner" // Проверь, что имя модуля совпадает с первой строкой в твоем go.mod
)

// BuildMainWindow собирает все элементы графического интерфейса и связывает их с логикой сканера.
func BuildMainWindow(myApp fyne.App) fyne.Window {
	// Создаем главное окно приложения с заголовком и стартовым размером
	win := myApp.NewWindow("Контроль продления полисов")
	win.Resize(fyne.NewSize(900, 620))

	// Переменные состояния UI: выбранная папка и текущий список найденных полисов
	var selectedDir string
	var records []models.PolicyRecord

	// Метка для отображения выбранного пути
	dirLabel := widget.NewLabel("Директория не выбрана")
	dirLabel.TextStyle = fyne.TextStyle{Italic: true}

	// Кнопка открытия системного окна выбора папки
	selectDirBtn := widget.NewButton("1. Выбрать корневую папку...", func() {
		dialog.ShowFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}
			// Сохраняем путь (например, "D:\Документы\Клиенты") и обновляем текст на экране
			selectedDir = uri.Path()
			dirLabel.SetText(selectedDir)
			dirLabel.TextStyle = fyne.TextStyle{Bold: true}
		}, win)
	})

	// Поле для ввода имени целевой вложенной папки (например, "2026")
	subfolderEntry := widget.NewEntry()
	subfolderEntry.SetPlaceHolder("Например: 2026 (оставьте пустым, чтобы проверить все папки)")

	// Первый селект: выбор числа от 1 до 10
	countSelect := widget.NewSelect([]string{
		"1", "2", "3", "4", "5", "6", "7", "8", "9", "10",
	}, nil)
	countSelect.SetSelected("3") // По умолчанию ставим "3"

	// Второй селект: выбор единицы измерения (день, неделя, месяц)
	unitSelect := widget.NewSelect([]string{
		"день / дней",
		"неделя / недель",
		"месяц / месяцев",
	}, nil)
	unitSelect.SetSelected("неделя / недель") // В связке с "3" по умолчанию получится "3 недели"

	// Объединяем два селекта в одну горизонтальную группу
	periodControls := container.NewHBox(countSelect, unitSelect)

	// Строка статуса внизу панели управления
	statusLabel := widget.NewLabel("Выберите корневую папку и нажмите «Запустить проверку»")

	// Создаем интерактивную таблицу для вывода клиентов и дат
	table := widget.NewTable(
		// Функция 1: сообщает таблице, сколько сейчас строк и колонок
		func() (int, int) {
			return len(records) + 1, 4 // +1 строка под шапку таблицы, 4 колонки
		},
		// Функция 2: создает шаблонный виджет для каждой ячейки
		func() fyne.CanvasObject {
			return widget.NewLabel("Шаблон")
		},
		// Функция 3: заполняет конкретную ячейку данными по её координатам (Row, Col)
		func(id widget.TableCellID, cell fyne.CanvasObject) {
			label := cell.(*widget.Label)

			// Нулевая строка — это заголовки столбцов
			if id.Row == 0 {
				label.TextStyle = fyne.TextStyle{Bold: true}
				switch id.Col {
				case 0:
					label.SetText("ФИО клиента (из PDF)")
				case 1:
					label.SetText("Дата окончания")
				case 2:
					label.SetText("Осталось дней")
				case 3:
					label.SetText("Папка / Файл")
				}
				return
			}

			// Остальные строки — данные из слайса records (индекс смещен на -1 из-за шапки)
			label.TextStyle = fyne.TextStyle{Bold: false}
			rec := records[id.Row-1]

			switch id.Col {
			case 0:
				label.SetText(rec.ClientName)
			case 1:
				label.SetText(rec.ExpiryDate.Format("02.01.2006"))
			case 2:
				label.SetText(fmt.Sprintf("%d дн.", rec.DaysLeft))
			case 3:
				label.SetText(fmt.Sprintf("%s / %s", rec.FolderPath, rec.FileName))
			}
		},
	)

	// Задаем комфортную ширину для каждой колонки таблицы
	table.SetColumnWidth(0, 270) // ФИО клиента
	table.SetColumnWidth(1, 130) // Дата окончания
	table.SetColumnWidth(2, 120) // Осталось дней
	table.SetColumnWidth(3, 330) // Путь и имя файла

	// Кнопка копирования всего найденного списка в системный буфер обмена
	copyBtn := widget.NewButton("Скопировать список", func() {
		if len(records) == 0 {
			dialog.ShowInformation("Пусто", "Список пуст — нечего копировать.", win)
			return
		}

		// Формируем читаемый текстовый список построчно
		var sb strings.Builder
		sb.WriteString("Список полисов к продлению:\n")
		for i, r := range records {
			sb.WriteString(fmt.Sprintf("%d. %s — истекает %s (осталось %d дн.) | Файл: %s\n",
				i+1,
				r.ClientName,
				r.ExpiryDate.Format("02.01.2006"),
				r.DaysLeft,
				r.FileName,
			))
		}

		// Записываем текст в буфер обмена ОС (Windows/Linux)
		win.Clipboard().SetContent(sb.String())
		statusLabel.SetText(fmt.Sprintf("Скопировано записей в буфер обмена: %d", len(records)))
	})
	copyBtn.Disable() // Пока данных нет, кнопка неактивна

	// Главная кнопка запуска сканирования
	var scanBtn *widget.Button
	scanBtn = widget.NewButton("2. Запустить проверку", func() {
		if selectedDir == "" {
			dialog.ShowInformation("Ошибка", "Сначала выберите корневую директорию!", win)
			return
		}

		// Переводим выбранные число и единицу измерения в месяцы и дни
		months, days := calculateLookahead(countSelect.Selected, unitSelect.Selected)

		// Собираем конфигурацию для сканера
		cfg := models.ScanConfig{
			RootDir:         selectedDir,
			TargetSubfolder: subfolderEntry.Text,
			LookaheadMonths: months,
			LookaheadDays:   days,
		}

		// Блокируем кнопку на время работы, чтобы не запустить два сканирования одновременно
		scanBtn.Disable()
		copyBtn.Disable()
		statusLabel.SetText("Идет сканирование PDF-файлов, подождите...")

		// Запускаем тяжелый обход файлов в отдельной горутине, чтобы окно не зависло
		go func() {
			foundRecords, err := scanner.ScanPolicies(cfg)

			// После завершения работы сканера возвращаем кнопку в активное состояние
			scanBtn.Enable()

			if err != nil {
				statusLabel.SetText("Ошибка сканирования: " + err.Error())
				return
			}

			// Обновляем данные и перерисовываем таблицу
			records = foundRecords
			table.Refresh()

			if len(records) > 0 {
				copyBtn.Enable()
				statusLabel.SetText(fmt.Sprintf("Готово! Найдено полисов к продлению: %d", len(records)))
			} else {
				statusLabel.SetText("Готово! Полисов, истекающих в выбранный период, не найдено.")
			}
		}()
	})

	// Компонуем верхнюю панель управления с помощью вертикальных и горизонтальных контейнеров
	topControls := container.NewVBox(
		container.NewHBox(selectDirBtn, dirLabel),
		widget.NewSeparator(),
		container.NewGridWithColumns(2,
			container.NewVBox(
				widget.NewLabel("Целевая внутренняя папка (необязательно):"),
				subfolderEntry,
			),
			container.NewVBox(
				widget.NewLabel("За какой период проверять продление:"),
				periodControls,
			),
		),
		container.NewHBox(scanBtn, copyBtn),
		statusLabel,
		widget.NewSeparator(),
	)

	// NewBorder размещает topControls сверху, а table растягивает на всё оставшееся пространство окна
	content := container.NewBorder(topControls, nil, nil, nil, table)
	win.SetContent(content)

	return win
}

// calculateLookahead переводит число (1..10) и единицу измерения (день, неделя, месяц) в месяцы и дни.
func calculateLookahead(countStr string, unitStr string) (int, int) {
	// Преобразуем строку "1".."10" в целое число
	count, err := strconv.Atoi(countStr)
	if err != nil || count < 1 {
		count = 1
	}

	switch unitStr {
	case "день / дней":
		return 0, count
	case "неделя / недель":
		return 0, count * 7 // Каждая неделя — это 7 дней
	case "месяц / месяцев":
		return count, 0 // Используем точный календарный сдвиг по месяцам
	default:
		return 1, 0
	}
}
