package scanner

import (
	"os"
	"path/filepath"
	"policy-checker/internal/models"
	"testing"
	"time"
)

func TestFindMaxDate(t *testing.T) {
	text := "рожден 01.01.1980 договор 15.03.2025 срок 25.01.2027 и 31.12.2026"
	got := findMaxDate(text)
	want := time.Date(2027, 1, 25, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("findMaxDate = %v, want %v", got, want)
	}
}

func TestFindMaxDateOutOfRange(t *testing.T) {
	text := "рожден 01.01.1980 пенсия 01.01.2050"
	if got := findMaxDate(text); !got.IsZero() {
		t.Fatalf("ожидали zero-дату (все вне окна 2024..2040), получили %v", got)
	}
}

func TestFindExpiryDatePrefersPo(t *testing.T) {
	// реальный кейс: "с09.12.2025г.по08.12.2026" + чужая дата 2037 из другого поля
	text := "страхованияc09.12.2025г.по08.12.2026 прочее 22.12.2037"
	got := findExpiryDate(text)
	want := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("findExpiryDate = %v, want %v (дата после 'по', а не max по тексту)", got, want)
	}
}

func TestDateRegexAfterLetter(t *testing.T) {
	m := dateRegex.FindStringSubmatch("c09.12.2025г.")
	if len(m) < 3 || m[2] != "09.12.2025" {
		t.Fatalf("дата после буквы должна находиться, получили %v", m)
	}
}

func TestExtractClientNames(t *testing.T) {
	text := "Страховой Полис Обязательного Иванов Иван Иванович Петров Петр Петрович " +
		"Иванов Иван Иванович СИДОРОВ СИДОР СИДОРОВИЧ Закона Российской Федерации ПОДПИСАН ЭЛЕКТРОННОЙ ПОДПИСЬЮВ"
	got := extractClientNames(text)
	want := []string{"Иванов Иван Иванович", "Петров Петр Петрович", "СИДОРОВ СИДОР СИДОРОВИЧ"}
	if len(got) != len(want) {
		t.Fatalf("получили %d ФИО (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ФИО[%d] = %q, want %q (порядок первого появления)", i, got[i], want[i])
		}
	}
}

func TestExtractClientNamesGluedText(t *testing.T) {
	// PDF без пробелов: "СтраховательОрловНиколайАлексеевич"
	text := "Датазаключениядоговора:23октября2026г.СтраховательОрловНиколайАлексеевичДатаРождения01.01.1980"
	got := extractClientNames(text)
	if len(got) != 1 || got[0] != "Орлов Николай Алексеевич" {
		t.Fatalf("слипшееся ФИО должно находиться и раздвигаться, получили %v", got)
	}
}

func TestExtractClientNamesEmpty(t *testing.T) {
	if got := extractClientNames("просто текст без фамилий и шапок"); len(got) != 0 {
		t.Fatalf("ожидали пустой список, получили %v", got)
	}
}

func TestHasTargetFolderInPath(t *testing.T) {
	rel := filepath.Join("СТО проц", "2026", "polis.pdf")
	if !hasTargetFolderInPath(rel, "2026") {
		t.Fatal("папка 2026 в пути должна находиться")
	}
	if hasTargetFolderInPath(rel, "2025") {
		t.Fatal("папки 2025 в пути нет, фильтр должен отсеять")
	}
}

func TestIsOSAGO(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"полис осаго серии ххх", true},
		{"полис обязательного страхования гражданской ответственности", true},
		{"договор купли-продажи автомобиля", false},
	}
	for _, c := range cases {
		if got := isOSAGO(c.text); got != c.want {
			t.Fatalf("isOSAGO(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestCollectPDFPathsTargetFilter(t *testing.T) {
	root := t.TempDir()
	mk := func(rel string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join("2026", "a.pdf"))
	mk(filepath.Join("2026", "b.pdf"))
	mk(filepath.Join("2025", "c.pdf"))
	mk(filepath.Join("2026", "notes.txt"))

	paths, err := collectPDFPaths(root, "2026")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 {
		t.Fatalf("ожидали 2 pdf из папки 2026, получили %d: %v", len(paths), paths)
	}
}

func TestScanPoliciesEmptyDir(t *testing.T) {
	cfg := models.ScanConfig{RootDir: t.TempDir(), Workers: 4, LookaheadMonths: 1}
	recs, err := ScanPolicies(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("пустая директория должна дать пустой список, получили %d", len(recs))
	}
}

func TestScanPoliciesProgressCountsAllFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.pdf", "b.pdf", "c.pdf"} {
		// пустые pdf: разбор упадёт на открытии, но прогресс обязан учесть каждый файл
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := models.ScanConfig{RootDir: root, Workers: 3, LookaheadMonths: 1}
	lastDone, lastTotal := 0, 0
	recs, err := ScanPoliciesWithProgress(cfg, func(done, total int) {
		lastDone, lastTotal = done, total
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("битые pdf не должны давать записи, получили %d", len(recs))
	}
	if lastDone != 3 || lastTotal != 3 {
		t.Fatalf("прогресс = %d/%d, want 3/3 (учитываются все файлы, не только найденные)", lastDone, lastTotal)
	}
}