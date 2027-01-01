package e2e_test

import (
	"archive/zip"
	"context"
	"debug/buildinfo"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/sessionenv"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// The go command records a module's version in what it builds from a download,
// and since Go 1.24 also in a working copy's build, by its tag in git. The
// module built here has the product's name and its file with the version, but
// none of its dependencies, which a proxy would have to serve as well.
func TestVersion_IsThatOfADownloadedModuleAndDevForAWorkingCopy(t *testing.T) {
	skiptest.NotInShortRun(t, "it builds four programs and runs them")
	versionFile, err := os.ReadFile("../cli/version.go")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":                  "module " + modulePath + "\n\ngo 1.26\n",
		"internal/cli/version.go": string(versionFile),
		"cmd/loadline/main.go": "package main\n\nimport (\n\t\"os\"\n\n\t\"" + modulePath + "/internal/cli\"\n)\n\n" +
			"func main() { _, _ = os.Stdout.WriteString(cli.Version) }\n",
	}
	b := newGoBuilds(t)
	const command, stamp = modulePath + "/cmd/loadline", "-ldflags=-X " + modulePath + "/internal/cli.Version=0.2.0-stamped"

	for name, tt := range map[string]struct {
		version string
		flags   []string
		want    string
	}{
		"a release":                      {version: "v0.2.0", want: "0.2.0"},
		"a pre-release":                  {version: "v0.3.0-rc.1", want: "0.3.0-rc.1"},
		"a version given with the build": {version: "v0.2.1", flags: []string{stamp}, want: "0.2.0-stamped"},
	} {
		t.Run(name, func(t *testing.T) {
			b.publish(t, tt.version, files)
			b.run(t, b.bin, "go", slices.Concat([]string{"install"}, tt.flags, []string{command + "@" + tt.version})...)

			if got := b.run(t, b.bin, b.exe()); got != tt.want {
				t.Errorf("installed as %s, it names itself %q, want %q", tt.version, got, tt.want)
			}
		})
	}

	t.Run("a working copy of a release", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			skiptest.OutsideCI(t, "git is not on PATH, and the working copy needs a tag: %v", err)
		}
		copied := t.TempDir()
		for name, content := range files {
			path := filepath.Join(copied, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		b.run(t, copied, "git", "init", "--quiet")
		b.run(t, copied, "git", "add", ".")
		b.run(t, copied, "git", "-c", "user.name=example", "-c", "user.email=example@example.com", "commit", "--quiet", "--message=release")
		b.run(t, copied, "git", "tag", "v0.2.0")
		b.run(t, copied, "go", "install", "-buildvcs=true", "./cmd/loadline")

		info, err := buildinfo.ReadFile(b.exe())
		if err != nil {
			t.Fatal(err)
		}
		if info.Main.Version != "v0.2.0" {
			t.Fatalf("the go command recorded the version %q, want the tag's, v0.2.0", info.Main.Version)
		}
		if got := b.run(t, b.bin, b.exe()); got != "dev" {
			t.Errorf("built from a working copy, it names itself %q, want dev", got)
		}
	})
}

// goBuilds runs the go command on modules that a folder serves.
type goBuilds struct {
	proxy, bin string
	env        []string
}

func newGoBuilds(t *testing.T) goBuilds {
	t.Helper()
	b := goBuilds{proxy: t.TempDir(), bin: t.TempDir()}
	served := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(b.proxy), "/")}
	// In a git hook, git's variables lead every git command to the hook's
	// repository.
	b.env = slices.DeleteFunc(sessionenv.Strip(unsealedEnv), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
	b.env = append(b.env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"CGO_ENABLED=0", "GOBIN="+b.bin, "GOTOOLCHAIN=local", "GOWORK=off",
		"GOPROXY="+served.String(), "GONOPROXY=none", "GOSUMDB=off",
		// Made-up versions of the module must not get into the user's own
		// cache. Without the flag, the files in it could not be removed.
		"GOMODCACHE="+t.TempDir(), "GOFLAGS=-modcacherw")
	return b
}

// publish serves files as version of the module.
func (b goBuilds) publish(t *testing.T, version string, files map[string]string) {
	t.Helper()
	versions := filepath.Join(b.proxy, filepath.FromSlash(modulePath), "@v")
	if err := os.MkdirAll(versions, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"list":            version + "\n",
		version + ".info": `{"Version":"` + version + `"}`,
		version + ".mod":  files["go.mod"],
	} {
		if err := os.WriteFile(filepath.Join(versions, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := os.Create(filepath.Join(versions, version+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = archive.Close() }()
	packed := zip.NewWriter(archive)
	for name, content := range files {
		file, err := packed.Create(modulePath + "@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := packed.Close(); err != nil {
		t.Fatal(err)
	}
}

func (b goBuilds) exe() string { return filepath.Join(b.bin, "loadline"+exeSuffix()) }

// run runs program in dir and returns what it printed to standard output.
func (b goBuilds) run(t *testing.T, dir, program string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), buildBound)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // G204: the go tool, git or what the test built
	cmd.Dir, cmd.Env = dir, b.env
	var said strings.Builder
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", program, args, err, &said)
	}
	return string(out)
}
