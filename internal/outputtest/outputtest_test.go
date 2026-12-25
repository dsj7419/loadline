package outputtest

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestOf_SeesEveryWayToPrintAndLog(t *testing.T) {
	for name, print := range map[string]func(){
		"stdout":            func() { fmt.Println("harbor") },
		"stderr":            func() { fmt.Fprintln(os.Stderr, "harbor") },
		"slog, for a debug": func() { slog.Debug("x", "name", "harbor") },
		"log":               func() { log.Print("harbor") },
	} {
		t.Run(name, func(t *testing.T) {
			if got := Of(t, print); !strings.Contains(got, "harbor") {
				t.Errorf("Of = %q; want what was printed", got)
			}
		})
	}
	if got := Of(t, func() {}); got != "" {
		t.Errorf("Of = %q for nothing printed", got)
	}
}

func TestOf_LeadsTheOutputBack(t *testing.T) {
	stdout, stderr, logger, logTo, logFlags := os.Stdout, os.Stderr, slog.Default(), log.Writer(), log.Flags()

	func() {
		defer func() { _ = recover() }()
		Of(t, func() { panic("stopped") })
	}()

	if os.Stdout != stdout || os.Stderr != stderr || slog.Default() != logger || log.Writer() != logTo || log.Flags() != logFlags {
		t.Error("the output does not go where it went before")
	}
}
