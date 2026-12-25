package doctor_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/doctor"
	"github.com/dsj7419/loadline/internal/fslink"
)

// shareTranscripts gives w a home with a main account, whose settings.json holds
// shared, and the account b, which shares its projects and has own in its own
// settings.json. It returns the folder of b.
func shareTranscripts(t *testing.T, w *world, shared, own string) string {
	t.Helper()
	w.deps.Home = t.TempDir()
	main, folder := filepath.Join(w.deps.Home, ".claude"), filepath.Join(w.deps.Home, ".claude-b")
	w.write(filepath.Join(main, "settings.json"), shared)
	w.write(filepath.Join(folder, "settings.json"), own)
	if err := os.Mkdir(filepath.Join(main, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fslink.LinkDir(filepath.Join(folder, "projects"), filepath.Join(main, "projects")); err != nil {
		t.Fatal(err)
	}
	w.deps.OtherAccounts = []string{folder}
	return folder
}

func TestDoctor_WarnsAboutSharedCredentials(t *testing.T) {
	const shared = `{"env": {"ANTHROPIC_API_KEY": "s3cret"}, "apiKeyHelper": "s3cret"}`
	w := newWorld(t)
	shareTranscripts(t, w, shared, `{}`)

	assertChecks(t, named(w.run(), "shared settings", "transcripts"), []doctor.Check{{
		Name: "shared settings", Status: doctor.Warn,
		Detail: filepath.Join(w.deps.Home, ".claude", "settings.json") + " sets ANTHROPIC_API_KEY and apiKeyHelper. " +
			"Every account that gets these settings uses that, and no sign-in of its own. " +
			"To keep the accounts apart, give it to one account only.",
	}})

	w.deps.OtherAccounts = nil
	assertChecks(t, named(w.run(), "shared settings", "transcripts"), nil)

	w = newWorld(t)
	shareTranscripts(t, w, `{"env": {"ANTHROPIC_MODEL": "opus"}}`, `{}`)
	assertChecks(t, named(w.run(), "shared settings", "transcripts"), nil)
}

func TestDoctor_WarnsWhenAnAccountKeepsTheSharedTranscriptsForAShorterTime(t *testing.T) {
	w := newWorld(t)
	folder := shareTranscripts(t, w, `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 20}`)
	own := filepath.Join(folder, "settings.json")
	long := filepath.Join(w.deps.Home, ".claude-c")
	w.write(filepath.Join(long, "settings.json"), `{}`)
	w.deps.OtherAccounts = append(w.deps.OtherAccounts, long, filepath.Join(w.deps.Home, ".claude-d"))

	assertChecks(t, named(w.run(), "shared settings", "transcripts"), []doctor.Check{{
		Name: "transcripts", Status: doctor.Warn,
		Detail: own + " sets cleanupPeriodDays to 20, and " + filepath.Join(w.deps.Home, ".claude", "settings.json") + " sets it to 365. " +
			"The two share their transcripts, so a session of this account that runs without the shared settings " +
			"deletes the main account's as well once they are older than its own settings say. Set it to 365 in " + own + ".",
	}})

	w.write(own, `{"cleanupPeriodDays": 365}`)
	assertChecks(t, named(w.run(), "shared settings", "transcripts"), nil)

	w.write(own, `{"cleanupPeriodDays": 20}`)
	w.deps.Home = ""
	assertChecks(t, named(w.run(), "shared settings", "transcripts"), nil)
}
