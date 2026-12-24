package foreground

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fakeclaude"
)

// The program reads what is typed, prints for itself and works in the folder
// the terminal is in, as if it had been started there by hand.
func TestRun_HandsOverTheStreamsAndTheWorkingFolder(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	cmd := launcher(t, handOff{
		Path: fakeclaude.Install(t, t.TempDir()),
		Env:  claudeEnv(report, fakeclaude.StdoutVar+"=hello\n", fakeclaude.ReadStdinVar+"=1", fakeclaude.ExitVar+"=3"),
	})
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("typed\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("the launcher ended with %v, want the program's exit code 3; it said %q", err, stderr.String())
	}

	if stdout.String() != "hello\n" || stderr.Len() != 0 {
		t.Errorf("standard output and error hold %q and %q, want only what the program printed, %q", stdout.String(), stderr.String(), "hello\n")
	}
	got := fakeclaude.ReadReport(t, report)
	if got.Stdin != "typed\n" {
		t.Errorf("the program read %q, want %q", got.Stdin, "typed\n")
	}
	gotDir, err := os.Stat(got.WorkDir)
	if err != nil {
		t.Fatal(err)
	}
	wantDir, err := os.Stat(cmd.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gotDir, wantDir) {
		t.Errorf("the program ran in %s, want %s", got.WorkDir, cmd.Dir)
	}
}

// Unix would run a bare name from the working folder, which can be any
// project's, and Windows look it up on PATH.
func TestRun_RefusesAPathThatIsNotAbsolute(t *testing.T) {
	t.Chdir(filepath.Dir(fakeclaude.Install(t, t.TempDir())))
	report := filepath.Join(t.TempDir(), "report")
	name := "claude"
	if runtime.GOOS == "windows" {
		name = "claude.exe"
	}
	for _, path := range []string{name, "." + string(filepath.Separator) + name, ""} {
		t.Run(path, func(t *testing.T) {
			cmd := launcher(t, handOff{Path: path, Env: claudeEnv(report)})

			out, err := cmd.CombinedOutput()

			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != launcherFailed || !strings.Contains(string(out), "not an absolute path") {
				t.Errorf("the launcher ended with %v and said %q, want an error about the path", err, out)
			}
			if _, err := os.Stat(report); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("claude ran from the working folder: %v", err)
			}
		})
	}
}

// An unsafe argument is refused before anything looks for the batch file, let
// alone runs it. Only Windows runs one through cmd.exe.
func TestRun_ChecksBatchFilesFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claude.cmd")

	_, err := Run(path, []string{"-p", "a&b"}, os.Environ())

	if runtime.GOOS != "windows" {
		if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrUnsafeBatch) {
			t.Errorf("Run gave %v, want only that there is no such file", err)
		}
		return
	}
	refused, ok := errors.AsType[*BatchError](err)
	if want := (BatchError{Program: path, Arg: 1, Char: '&'}); !ok || *refused != want {
		t.Errorf("Run gave %v, want the refusal %v", err, &want)
	}
}

// A context that ends would kill the program in the middle of its work, and
// loadline's own ends at the first Ctrl+C, which is the program's to act on.
func TestRun_NeverUsesCommandContext(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		read++
		ast.Inspect(file, func(node ast.Node) bool {
			if name, ok := node.(*ast.Ident); ok && name.Name == "CommandContext" {
				t.Errorf("%s uses CommandContext", path)
			}
			return true
		})
	}
	if read == 0 {
		t.Error("found no source files to read")
	}
}
