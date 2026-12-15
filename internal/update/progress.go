// Shows activity while an update installs.
package update

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bettertomorrow-dev/rundevrun/internal/terminal"
	"github.com/charmbracelet/x/term"
)

func startProgress(out io.Writer, latest string) func() {
	message := fmt.Sprintf("Updating rundevrun to %s... Be patient.", latest)
	fd, isTerminal := terminal.FD(out)
	var width int
	if isTerminal {
		width, _, _ = term.GetSize(fd)
	}
	if !isTerminal || os.Getenv("TERM") == "dumb" || (width > 0 && width <= len(message)+2) {
		fmt.Fprintln(out, message)
		return func() {}
	}

	const frames = "|/-\\"
	colors := [...]string{"36", "32", "33", "35", "34"}
	color := terminal.ColorEnabled(out)
	fmt.Fprintf(out, "%s %s", terminal.Symbol(frames[:1], colors[0], color), message)

	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		frame, shade := 0, 0
		for {
			select {
			case <-ticker.C:
				frame = (frame + 1) % len(frames)
				shade = (shade + 1) % len(colors)
				fmt.Fprint(out, "\r", terminal.Symbol(frames[frame:frame+1], colors[shade], color))
			case <-stop:
				fmt.Fprint(out, "\r \n")
				return
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}
