// Detects terminal output and applies the CLI color policy.
package terminal

import (
	"io"
	"os"

	"github.com/charmbracelet/x/term"
)

func FD(out io.Writer) (uintptr, bool) {
	terminal, ok := out.(interface{ Fd() uintptr })
	if !ok {
		return 0, false
	}
	fd := terminal.Fd()
	return fd, term.IsTerminal(fd)
}

func ColorEnabled(out io.Writer) bool {
	_, noColor := os.LookupEnv("NO_COLOR")
	_, isTerminal := FD(out)
	return isTerminal && !noColor && os.Getenv("TERM") != "dumb"
}

func Symbol(symbol, code string, color bool) string {
	if color {
		return "\x1b[" + code + "m" + symbol + "\x1b[0m"
	}
	return symbol
}
