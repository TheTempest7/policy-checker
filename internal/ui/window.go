package ui

import (
	"fmt"
	"policy-checker/internal/models"
	"policy-checker/internal/scanner"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

// BuildMainWindow собирает все элементы графического интерфейса и связывает их с логикой сканера.
func BuildMainWindow(myApp fyne.App) fyne.Window {
	win := myApp.NewWindow("Контроль продления полисов")
	win.Resize(fyne.NewSize(900, 620))

	// Переменные состояния UI: выбранная папка и текущий список найденных полисов.
	// records читается/пишется только внутри fyne.Do (главный поток) — гонок с таблицей нет.
	var selectedDir string
	var records []models.PolicyRecord
	var selectedRow = -1 // выделенная строка таблицы (индекс в records), -1 = ничего
	var copyNameBtn *widget.Button

	dirLabel := widget.NewLabel("Директория не выбрана")
	dirLabel.TextStyle = fyne.TextStyle{Italic: true}

	selectDirBtn := widget.NewButton("1. Выбрать корневую папку...", func() {
		dialog.ShowFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}
			selectedDir = uri.Path()
			dirLabel.SetText(selectedDir)
			dirLabel.TextStyle = fyne.TextStyle{Bold: true}
		}, win)
	})

	subfolderEntry := widget.NewEntry()
	subfolderEntry.SetPlaceHolder("Например: 2026 (оставьте пустым, чтобы проверить все папки)")

	countSelect := widget.NewSelect([]string{
		"1", "2", "3", "4", "5", "6", "7", "8", "9", "10",
	}, nil)
	countSelect.SetSelected("3")

	unitSelect := widget.NewSelect([]string{
		"день / дней",
		"неделя / недель",
		"месяц / месяцев",
	}, nil)
	unitSelect.SetSelected("неделя / недель")

	periodControls := container.NewHBox(countSelect, unitSelect)

	// Сколько файлов разбирать параллельно: ограниченный пул горутин = ограниченная память
	workersSelect := widget.NewSelect([]string{"1", "2", "4", "8", "16"}, nil)
	workersSelect.SetSelected("4")

	// Режим поиска: по умолчанию показываем и истекающие, и просроченные
	// (просроченный полис = продлевать прямо сейчас, прятать его нельзя)
	modeSelect := widget.NewSelect([]string{
		"истекающие + просроченные",
		"только истекающие в период",
		"все полисы ОСАГО",
	}, nil)
	modeSelect.SetSelected("истекающие + просроченные")

	statusLabel := widget.NewLabel("Выберите корневую папку и нажмите «Запустить проверку»")

	table := widget.NewTable(
		func() (int, int) {
			return len(records) + 1, 4
		},
		func() fyne.CanvasObject {
			return widget.NewLabel("Шаблон")
		},
		func(id widget.TableCellID, cell fyne.CanvasObject) {
			label := cell.(*widget.Label)

			if id.Row == 0 {
				label.TextStyle = fyne.TextStyle{Bold: true}
				switch id.Col {
				case 0:
					label.SetText("ФИО из полиса (все)")
				case 1:
					label.SetText("Дата окончания")
				case 2:
					label.SetText("Осталось дней")
				case 3:
					label.SetText("Папка / Файл")
				}
				return
			}

			label.TextStyle = fyne.TextStyle{Bold: false}
			rec := records[id.Row-1]

			switch id.Col {
			case 0:
				names := rec.ClientName
				if len(rec.ClientNames) > 0 {
					names = strings.Join(rec.ClientNames, "; ")
				}
				label.SetText(names)
			case 1:
				label.SetText(rec.ExpiryDate.Format("02.01.2006"))
			case 2:
				if rec.DaysLeft < 0 {
					label.SetText(fmt.Sprintf("просрочен %d дн.", -rec.DaysLeft))
				} else {
					label.SetText(fmt.Sprintf("%d дн.", rec.DaysLeft))
				}
			case 3:
				label.SetText(fmt.Sprintf("%s / %s", rec.FolderPath, rec.FileName))
			}
		},
	)

	// Выделение строки запоминается для кнопки «Скопировать имя файла»
	table.OnSelected = func(id widget.TableCellID) {
		if id.Row == 0 {
			return // шапка не выделяется
		}
		selectedRow = id.Row - 1
		if copyNameBtn != nil {
			copyNameBtn.Enable()
		}
	}

	table.SetColumnWidth(0, 320) // ФИО (может быть несколько)
	table.SetColumnWidth(1, 130)
	table.SetColumnWidth(2, 120)
	table.SetColumnWidth(3, 330)

	copyBtn := widget.NewButton("Скопировать список", func() {
		if len(records) == 0 {
			dialog.ShowInformation("Пусто", "Список пуст — нечего копировать.", win)
			return
		}

		var sb strings.Builder
		sb.WriteString("Список полисов к продлению:\n")
		for i, r := range records {
			names := r.ClientName
			if len(r.ClientNames) > 0 {
				names = strings.Join(r.ClientNames, "; ")
			}
			days := fmt.Sprintf("осталось %d дн.", r.DaysLeft)
			if r.DaysLeft < 0 {
				days = fmt.Sprintf("просрочен %d дн.", -r.DaysLeft)
			}
			sb.WriteString(fmt.Sprintf("%d. %s — истекает %s (%s)\n   Файл: %s\n",
				i+1,
				names,
				r.ExpiryDate.Format("02.01.2006"),
				days,
				r.FullPath,
			))
		}

		win.Clipboard().SetContent(sb.String())
		statusLabel.SetText(fmt.Sprintf("Скопировано записей в буфер обмена: %d", len(records)))
	})
	copyBtn.Disable()

	// Копирует имя файла выделенной строки (одиночный клик по строке выделяет её)
	copyNameBtn = widget.NewButton("Скопировать имя файла", func() {
		if selectedRow < 0 || selectedRow >= len(records) {
			dialog.ShowInformation("Не выделено", "Кликните по строке в таблице, чтобы выделить полис.", win)
			return
		}
		name := records[selectedRow].FileName
		win.Clipboard().SetContent(name)
		statusLabel.SetText("Скопировано имя файла: " + name)
	})
	copyNameBtn.Disable()

	var scanBtn *widget.Button
	scanBtn = widget.NewButton("2. Запустить проверку", func() {
		if selectedDir == "" {
			dialog.ShowInformation("Ошибка", "Сначала выберите корневую директорию!", win)
			return
		}

		months, days := calculateLookahead(countSelect.Selected, unitSelect.Selected)
		workers, err := strconv.Atoi(workersSelect.Selected)
		if err != nil || workers < 1 {
			workers = 4
		}

		cfg := models.ScanConfig{
			RootDir:         selectedDir,
			TargetSubfolder: subfolderEntry.Text,
			LookaheadMonths: months,
			LookaheadDays:   days,
			Workers:         workers,
		}
		switch modeSelect.Selected {
		case "все полисы ОСАГО":
			cfg.AllPolicies = true
		case "только истекающие в период":
			// IncludeExpired=false: просроченные скрыты
		default:
			cfg.IncludeExpired = true
		}

		scanBtn.Disable()
		copyBtn.Disable()
		statusLabel.SetText("Идет сканирование PDF-файлов, подождите...")

		// Прогресс: коллбек зовётся из горутины-сборщика сканера; сам ограничиваем частоту
		// и обновляем метку только через fyne.Do (главный поток Fyne).
		var lastProgress time.Time
		progress := func(done, total int) {
			if time.Since(lastProgress) < 150*time.Millisecond {
				return
			}
			lastProgress = time.Now()
			fyne.Do(func() {
				statusLabel.SetText(fmt.Sprintf("Сканирование: %d из %d файлов...", done, total))
			})
		}

		// Тяжелый обход — в отдельной горутине, окно не зависает
		go func() {
			foundRecords, err := scanner.ScanPoliciesWithProgress(cfg, progress)

			// Все обращения к виджетам и к records — только в главном потоке через fyne.Do
			fyne.Do(func() {
				scanBtn.Enable()
				if err != nil {
					statusLabel.SetText("Ошибка сканирования: " + err.Error())
					return
				}
				records = foundRecords
				selectedRow = -1
				copyNameBtn.Disable()
				table.Refresh()
				if len(records) > 0 {
					copyBtn.Enable()
					statusLabel.SetText(fmt.Sprintf("Готово! Найдено полисов к продлению: %d", len(records)))
				} else {
					statusLabel.SetText("Готово! Полисов, истекающих в выбранный период, не найдено.")
				}
			})
		}()
	})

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
		container.NewHBox(
			widget.NewLabel("Параллельно файлов:"),
			workersSelect,
			widget.NewLabel("Режим:"),
			modeSelect,
		),
		container.NewHBox(scanBtn, copyBtn, copyNameBtn),
		statusLabel,
		widget.NewSeparator(),
	)

	content := container.NewBorder(topControls, nil, nil, nil, table)
	win.SetContent(content)

	return win
}

// calculateLookahead переводит число (1..10) и единицу измерения (день, неделя, месяц) в месяцы и дни.
func calculateLookahead(countStr string, unitStr string) (int, int) {
	count, err := strconv.Atoi(countStr)
	if err != nil || count < 1 {
		count = 1
	}

	switch unitStr {
	case "день / дней":
		return 0, count
	case "неделя / недель":
		return 0, count * 7
	case "месяц / месяцев":
		return count, 0
	default:
		return 1, 0
	}
}