package doctor

import (
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/install"
)

// checkSharing warns of what goes wrong between accounts that share the default
// one's files, and says nothing where nothing does. People also share them by
// links of their own, and change the settings later.
func checkSharing(d Deps) []Check {
	if d.Home == "" || len(d.OtherAccounts) == 0 {
		return nil
	}
	var checks []Check
	shared := filepath.Join(d.Home, ".claude", "settings.json")
	// A file that cannot be read shares nothing, and its own check says why.
	settings, _ := os.ReadFile(filepath.Clean(shared))
	if warning := install.SharedCredentialsWarning(shared, install.SharedCredentials(settings)); warning != "" {
		checks = append(checks, Check{Name: "shared settings", Status: Warn, Detail: warning})
	}
	for _, folder := range d.OtherAccounts {
		if problem := accountsetup.RetentionProblem(d.Home, folder, accountsetup.OSFS{}); problem != "" {
			checks = append(checks, Check{Name: "transcripts", Status: Warn, Detail: problem})
		}
	}
	return checks
}
