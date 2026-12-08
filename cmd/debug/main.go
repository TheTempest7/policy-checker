package main

import (
	"fmt"
	"os"
	"policy-checker/internal/scanner"
)

// cmd/debug: go run ./cmd/debug "path\to\policy.pdf" [more paths...]
// Prints why each file was or was not picked up by the scan.
func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: go run ./cmd/debug <path-to-pdf> [more paths...]")
		os.Exit(1)
	}
	for _, p := range os.Args[1:] {
		fmt.Println("=== " + p)
		fmt.Print(scanner.DiagnosePDF(p))
		fmt.Println()
	}
}