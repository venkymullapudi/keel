// Package term renders quiet, aligned terminal output with optional color.
package term

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Color is enabled unless NO_COLOR is set or stdout is not a terminal.
var Color = detect()

func detect() bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	if os.Getenv("KEEL_COLOR") == "1" || os.Getenv("FORCE_COLOR") != "" {
		return true
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func wrap(code, s string) string {
	if !Color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func Bold(s string) string   { return wrap("1", s) }
func Dim(s string) string    { return wrap("2", s) }
func Red(s string) string    { return wrap("31", s) }
func Green(s string) string  { return wrap("32", s) }
func Yellow(s string) string { return wrap("33", s) }
func Blue(s string) string   { return wrap("34", s) }
func Cyan(s string) string   { return wrap("36", s) }

// Glyphs.
const (
	OK   = "✓"
	Warn = "▲"
	Bad  = "✕"
	Dot  = "·"
	Arr  = "→"
)

// Header prints a section title.
func Header(w io.Writer, title string) {
	fmt.Fprintf(w, "\n%s\n", Bold(title))
}

// Row prints a label/value line with the label padded.
func Row(w io.Writer, label, value string) {
	fmt.Fprintf(w, "  %s %s\n", Dim(Pad(label, 10)), value)
}

// Pad right-pads s to n visible runes.
func Pad(s string, n int) string {
	if k := utf8.RuneCountInString(s); k < n {
		return s + strings.Repeat(" ", n-k)
	}
	return s
}

// Trunc shortens s to n runes with an ellipsis.
func Trunc(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// Bar draws a 0-100 meter.
func Bar(score, width int) string {
	fill := score * width / 100
	if fill > width {
		fill = width
	}
	s := strings.Repeat("━", fill)
	rest := Dim(strings.Repeat("━", width-fill))
	switch {
	case score < 30:
		s = Green(s)
	case score < 60:
		s = Yellow(s)
	default:
		s = Red(s)
	}
	return s + rest
}

// Plural formats a count with a naively pluralised noun: "1 file", "2 files".
func Plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Wrap splits text into lines of at most width runes, breaking on spaces.
func Wrap(s string, width int) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		if cur != "" && utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(w) > width {
			lines = append(lines, cur)
			cur = w
			continue
		}
		if cur != "" {
			cur += " "
		}
		cur += w
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}
