package cli_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/outputtest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/wire"
)

// threeAccountsAdded adds three accounts to the main one, so that there are
// three backups of the config, which are all that are kept. It returns the main
// account's folder, Loadline's, and the port in the config.
func threeAccountsAdded(t *testing.T) (mainFolder, loadlineHome string, port int) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	mainFolder = filepath.Join(home, ".claude")
	if err := os.MkdirAll(filepath.Join(mainFolder, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSettings(t, mainFolder, `{"model": "opus"}`)
	loadlineHome, port = stopHome(t), porttest.Free(t)
	hermetictest.WriteConfig(t, filepath.Join(loadlineHome, "config.json"),
		fmt.Sprintf(`{"claudePath": %q, "accounts": [{"configDir": "~/.claude", "label": "Main"}]}`, writeClaude(t, "2.1.330 (Claude Code)")), port)

	for _, name := range []string{"b", "c", "d"} {
		if got := run(t, "accounts", "add", name, "--purpose", "Work of "+name, "--no-mcp", "--yes"); got.code != 0 || got.stderr != "" {
			t.Fatalf("accounts add %s = %d, stderr %q; want 0 and none", name, got.code, got.stderr)
		}
	}
	var backups int
	for _, name := range filetest.Names(t, loadlineHome) {
		if strings.HasSuffix(name, ".bak") {
			backups++
		}
	}
	if backups != 3 {
		t.Fatalf("there are %d backups of the config; want 3", backups)
	}
	return mainFolder, loadlineHome, port
}

// A config edit leaves a backup beside the config, which can be in the data
// directory, and a server that finds something strange there does not start.
func TestAccountsAdd_ThenServeStarts(t *testing.T) {
	_, _, port := threeAccountsAdded(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	var stderr outputtest.Buffer
	go func() {
		done <- cli.RunServe(ctx, []string{"--no-open"}, console.IO{In: strings.NewReader(""), Out: io.Discard, Err: &stderr}, cli.SealedPlatform)
	}()

	waitServing(t, "the server to answer", serverclient.Client{BaseURL: wire.BaseURL(port)})

	cancel()
	select {
	case code := <-done:
		if code != 0 || stderr.String() != "" {
			t.Errorf("serve = %d, stderr %q; want 0 and none", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop")
	}
}

func TestAccountsAdd_ThenDoctorIsClean(t *testing.T) {
	mainFolder, loadlineHome, _ := threeAccountsAdded(t)

	got := run(t, "doctor", "--config-dir", mainFolder)

	if want := "✔ data directory: " + loadlineHome + "\n"; !strings.Contains(got.stdout, want) {
		t.Errorf("doctor stdout:\n%s\nwant the line %q", got.stdout, want)
	}
	for _, sharing := range []string{"shared settings", "transcripts"} {
		if strings.Contains(got.stdout, sharing) {
			t.Errorf("doctor's stdout holds %q:\n%s", sharing, got.stdout)
		}
	}
}
