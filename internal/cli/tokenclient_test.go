package cli_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/server/servertest"
)

func TestStatusAndOpen_MakeNoTokenForAnotherInstallationsServer(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, home string) (code int, stderr string){
		"status": func(t *testing.T, _ string) (int, string) {
			t.Helper()
			got := runStatus(t)
			return got.code, got.stderr
		},
		"open": func(t *testing.T, home string) (int, string) {
			t.Helper()
			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatal(err)
			}
			got := runOpen(t.Context(), cli.OpenOptions{Paths: paths, Platform: cli.SealedPlatform, Home: home, Exe: testExe})
			return got.code, got.stderr
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := stopHome(t)
			fake := servertest.Start(t, servertest.Ours(servertest.Token(2)))
			writeConfigPort(t, home, fake.Port)

			code, stderr := run(t, home)

			want := fmt.Sprintf("loadline: the server on port %d did not take this installation's token: it belongs to another installation\n", fake.Port)
			if code != 1 || stderr != want {
				t.Errorf("exit code %d, stderr %q; want 1, %q", code, stderr, want)
			}
			if _, err := os.Stat(filepath.Join(home, "token")); !os.IsNotExist(err) {
				t.Errorf("Stat of the token file: %v; want %v", err, fs.ErrNotExist)
			}
		})
	}
}
