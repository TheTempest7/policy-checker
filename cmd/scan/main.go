package main

import (
	"fmt"
	"os"
	"policy-checker/internal/models"
	"policy-checker/internal/scanner"
	"strings"
)

// cmd/scan: консольный прогон того же сканера, что и в GUI.
// go run ./cmd/scan <root> [subfolder] [mode]
// mode: expiring (по умолчанию: истекающие+просроченные), strict (только истекающие), all (все полисы)
func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: go run ./cmd/scan <root> [subfolder] [expiring|strict|all]")
		os.Exit(1)
	}
	cfg := models.ScanConfig{
		RootDir:         os.Args[1],
		LookaheadMonths: 0,
		LookaheadDays:   21,
		IncludeExpired:  true,
	}
	if len(os.Args) > 2 {
		cfg.TargetSubfolder = os.Args[2]
	}
	if len(os.Args) > 3 {
		switch os.Args[3] {
		case "strict":
			cfg.IncludeExpired = false
		case "all":
			cfg.AllPolicies = true
		}
	}
	recs, err := scanner.ScanPolicies(cfg)
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
	fmt.Printf("found %d policies\n", len(recs))
	for _, r := range recs {
		days := fmt.Sprintf("%d d", r.DaysLeft)
		if r.DaysLeft < 0 {
			days = fmt.Sprintf("OVERDUE %d d", -r.DaysLeft)
		}
		fmt.Printf("%s | %s | %s | %s\n",
			r.ExpiryDate.Format("02.01.2006"), days,
			strings.Join(r.ClientNames, "; "), r.FullPath)
	}
}