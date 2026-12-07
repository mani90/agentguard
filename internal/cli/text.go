package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func cliColorEnabled(w io.Writer) bool {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func cliPaint(text, code string, enabled bool) string {
	if !enabled || code == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func cliHeader(w io.Writer, command, title, subtitle string, width int, color bool) {
	fmt.Fprintf(w, "%s  %s\n", cliPaint("◆", "36;1", color),
		cliPaint("agentguard", "1", color)+cliPaint(" / "+command, "36;1", color)+cliPaint("  "+title, "2", color))
	if subtitle != "" {
		fmt.Fprintln(w, cliPaint(subtitle, "2", color))
	}
	cliRule(w, width, color)
}

func cliRule(w io.Writer, width int, color bool) {
	fmt.Fprintln(w, cliPaint(strings.Repeat("─", width), "2", color))
}

func cliField(w io.Writer, label, value, code string, width int, color bool) {
	fmt.Fprintf(w, "  %s  %s\n",
		cliPaint(fmt.Sprintf("%-*s", width, label), "2", color),
		cliPaint(value, code, color))
}
