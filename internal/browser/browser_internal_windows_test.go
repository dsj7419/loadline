package browser

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCandidates_WindowsInstallLocations(t *testing.T) {
	roots := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LOCALAPPDATA":      `C:\Users\dev\AppData\Local`,
	}
	getenv := func(name string) string { return roots[name] }
	for name, tail := range map[string]string{
		"brave":   `BraveSoftware\Brave-Browser\Application\brave.exe`,
		"chrome":  `Google\Chrome\Application\chrome.exe`,
		"edge":    `Microsoft\Edge\Application\msedge.exe`,
		"firefox": `Mozilla Firefox\firefox.exe`,
	} {
		t.Run(name, func(t *testing.T) {
			want := []string{
				`C:\Program Files\` + tail,
				`C:\Program Files (x86)\` + tail,
				`C:\Users\dev\AppData\Local\` + tail,
			}

			if got := candidates(name, getenv); !slices.Equal(got, want) {
				t.Errorf("candidates(%q) = %q, want %q", name, got, want)
			}
		})
	}
}

// An unset root must not become a path relative to whatever directory the
// server runs in.
func TestCandidates_SkipUnsetRoots(t *testing.T) {
	getenv := func(name string) string {
		if name == "LOCALAPPDATA" {
			return `C:\Users\dev\AppData\Local`
		}
		return ""
	}

	got := candidates("brave", getenv)

	want := []string{`C:\Users\dev\AppData\Local\BraveSoftware\Brave-Browser\Application\brave.exe`}
	if !slices.Equal(got, want) {
		t.Errorf("candidates = %q, want %q", got, want)
	}
}

func TestFirstInstalled_FindsTheInstalledCopy(t *testing.T) {
	programFiles, localAppData := t.TempDir(), t.TempDir()
	getenv := func(name string) string {
		return map[string]string{"ProgramFiles": programFiles, "LOCALAPPDATA": localAppData}[name]
	}
	brave := filepath.Join(localAppData, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")
	if err := os.MkdirAll(filepath.Dir(brave), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brave, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := firstInstalled(candidates("brave", getenv))

	if !ok || got != brave {
		t.Errorf("firstInstalled = %q, %v; want %q", got, ok, brave)
	}
	if got, ok := firstInstalled(candidates("chrome", getenv)); ok {
		t.Errorf("firstInstalled found chrome at %q, which is not installed", got)
	}
}

// Windows reads a program's name as it reads any path: it drops the dots and
// blanks at the end of a name and resolves "." and ".." folders, so a name
// with any of them after a batch file's runs the batch file, and one after
// an executable's runs the executable.
func TestResolve_KnowsABatchFileByItsNameAsWindowsReadsIt(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"browser.cmd", "chrome.exe"} {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		pref string
		want browserKind
	}{
		{pref: `browser.cmd\.`, want: batchFileKind},
		{pref: `browser.cmd/.`, want: batchFileKind},
		{pref: `browser.cmd\.\.`, want: batchFileKind},
		{pref: `browser.cmd\. `, want: batchFileKind},
		{pref: `browser.cmd \.`, want: batchFileKind},
		{pref: `browser.cmd. \.`, want: batchFileKind},
		{pref: `browser.cmd\...`, want: batchFileKind},
		{pref: `browser.cmd\sub\..`, want: batchFileKind},
		{pref: `chrome.exe\.`, want: chromiumKind},
		{pref: `browser.cmd\..\chrome.exe`, want: chromiumKind},
	} {
		t.Run(tc.pref, func(t *testing.T) {
			pref := dir + `\` + tc.pref

			program, kind := resolve(Browser{Pref: pref, AppWindow: true}, func(string) (string, bool) { return "", false })

			if program != pref || kind != tc.want {
				t.Errorf("resolve(%q) = %q, %v; want %q, %v", pref, program, kind, pref, tc.want)
			}
		})
	}
}

// A browser path named without its extension runs the file that PATHEXT
// finds for it first, as exec.Command finds it, so it is a batch file only
// when that file is one. A path that ends in an extension PATHEXT names runs
// that file or none; one that ends in any other is looked for further.
func TestResolve_KnowsABatchFileByTheFileWindowsRuns(t *testing.T) {
	const usual = ".COM;.EXE;.BAT;.CMD"
	for _, tc := range []struct {
		name string
		// pathext is PATHEXT, and pref the browser's name in its folder.
		pathext, pref string
		files         []string
		want          browserKind
	}{
		{name: "a .cmd beside the name", pathext: usual, pref: "browser", files: []string{"browser.cmd"}, want: batchFileKind},
		{name: "a .BAT beside the name", pathext: usual, pref: "browser", files: []string{"browser.BAT"}, want: batchFileKind},
		{name: "an .exe, which PATHEXT names before .cmd", pathext: usual, pref: "browser", files: []string{"browser.cmd", "browser.exe"}, want: chromiumKind},
		{name: "nothing beside the name", pathext: usual, pref: "browser", want: chromiumKind},
		{name: "a missing .exe", pathext: usual, pref: "browser.exe", files: []string{"browser.exe.cmd"}, want: chromiumKind},
		{name: "a missing .EXE without PATHEXT", pref: "browser.EXE", files: []string{"browser.EXE.cmd"}, want: chromiumKind},
		{name: "a missing .exe that PATHEXT does not name", pathext: ".BAT;.CMD", pref: "browser.exe", files: []string{"browser.exe.cmd"}, want: batchFileKind},
		{name: "a missing file of an extension added to PATHEXT", pathext: usual + ";.JS", pref: "browser.js", files: []string{"browser.js.cmd"}, want: chromiumKind},
		{name: "the same extension added without its dot", pathext: usual + ";JS", pref: "browser.js", files: []string{"browser.js.cmd"}, want: chromiumKind},
		{name: "an extension that PATHEXT does not name", pathext: usual, pref: "browser.js", files: []string{"browser.js.cmd"}, want: batchFileKind},
		{name: "a dot in the name", pathext: usual + ";", pref: "browser 1.2", files: []string{"browser 1.2.cmd"}, want: batchFileKind},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATHEXT", tc.pathext)
			dir := t.TempDir()
			for _, file := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, file), nil, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			pref := filepath.Join(dir, tc.pref)

			program, kind := resolve(Browser{Pref: pref, AppWindow: true}, func(string) (string, bool) { return "", false })

			if program != pref || kind != tc.want {
				t.Errorf("resolve(%q) = %q, %v; want %q, %v", pref, program, kind, pref, tc.want)
			}
		})
	}
}
