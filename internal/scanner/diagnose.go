package scanner

import (
	"fmt"
	"strings"
	"time"
)

// DiagnosePDF explains why a concrete file was or was not picked up by the scan:
// open/extract errors, text volume, OSAGO marker, all dates, max date, recognized names.
// Used by cmd/debug to debug "why wasn't this PDF found".
func DiagnosePDF(path string) string {
	var sb strings.Builder

	text, err := extractWithTimeout(path, 10*time.Second, func(stage string) {
		fmt.Println("  [stage] " + stage)
	})
	if err != nil {
		fmt.Fprintf(&sb, "OPEN/EXTRACT ERROR: %v\n", err)
		return sb.String()
	}
	fmt.Fprintf(&sb, "text length: %d bytes\n", len(text))
	sample := text
	if len(sample) > 600 {
		sample = sample[:600]
	}
	fmt.Fprintf(&sb, "text sample: %q\n", sample)

	lower := strings.ToLower(text)
	fmt.Fprintf(&sb, "isOSAGO: %v (осаго=%v, полис=%v, обязательн=%v)\n",
		isOSAGO(lower),
		strings.Contains(lower, "осаго"),
		strings.Contains(lower, "полис"),
		strings.Contains(lower, "обязательн"))

	var dates []string
	for _, m := range dateRegex.FindAllStringSubmatch(text, -1) {
		dates = append(dates, m[2])
	}
	fmt.Fprintf(&sb, "dates found (%d): %v\n", len(dates), dates)
	for _, kw := range []string{"траховател", "обственник", "одител"} {
		pos := strings.Index(strings.ToLower(text), kw)
		if pos >= 0 {
			lo := pos - 20
			if lo < 0 {
				lo = 0
			}
			hi := pos + 160
			if hi > len(text) {
				hi = len(text)
			}
			fmt.Fprintf(&sb, "context %q: %q\n", kw, text[lo:hi])
		}
	}
	for _, kw := range []string{"срок", "действия", "по"} {
		for i, idx := 0, 0; i < 3; i++ {
			pos := strings.Index(text[idx:], kw)
			if pos < 0 {
				break
			}
			pos += idx
			lo := pos - 40
			if lo < 0 {
				lo = 0
			}
			hi := pos + 60
			if hi > len(text) {
				hi = len(text)
			}
			fmt.Fprintf(&sb, "context %q: %q\n", kw, text[lo:hi])
			idx = pos + len(kw)
		}
	}
	maxDate := findExpiryDate(text)
	fmt.Fprintf(&sb, "chosen expiry (по-дата или max в окне ±3 года): %v\n", maxDate.Format("02.01.2006"))

	names := extractClientNames(text)
	fmt.Fprintf(&sb, "names (%d): %v\n", len(names), names)

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	limit := today.AddDate(0, 0, 21) // default UI period: 3 weeks
	if maxDate.IsZero() {
		sb.WriteString("VERDICT: no valid date -> skipped\n")
	} else if maxDate.After(limit) {
		fmt.Fprintf(&sb, "VERDICT: expiry %s is beyond default 3-week window (today %s .. %s) -> skipped in expiring modes; visible in mode 'все полисы ОСАГО'\n",
			maxDate.Format("02.01.2006"), today.Format("02.01.2006"), limit.Format("02.01.2006"))
	} else {
		fmt.Fprintf(&sb, "VERDICT: expiry %s <= window end %s -> found in default mode (истекающие + просроченные); expired=%v\n",
			maxDate.Format("02.01.2006"), limit.Format("02.01.2006"), maxDate.Before(today))
	}
	return sb.String()
}