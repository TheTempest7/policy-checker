package main

import (
	"policy-checker/internal/ui" // Убедись, что "policy-checker" совпадает с первой строкой твоего go.mod

	"fyne.io/fyne/v2/app"
)

func main() {
	// Шаг 1: Инициализируем графическое приложение Fyne
	myApp := app.New()

	// Шаг 2: Создаем главное окно со всеми элементами управления и таблицей
	mainWindow := ui.BuildMainWindow(myApp)

	// Шаг 3: Отображаем окно на экране и запускаем бесконечный цикл обработки событий (кликов)
	mainWindow.ShowAndRun()
}
