package config_test

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
)

// The config is on a drive that is not there now. The test names a volume that
// no computer has, since another test could give any free letter to a drive.
func TestLoad_ADriveThatIsGoneIsNotAMissingFile(t *testing.T) {
	const drive = `\\?\Volume{00000000-0000-0000-0000-000000000000}\`
	path := filepath.Join(drive, "loadline", "config.json")
	want := "read config " + path + ": " + drive + " is not there"

	if _, err := config.Load(path, home); err == nil || err.Error() != want {
		t.Errorf("Load: error\n%v\nwant\n%s", err, want)
	}
	if _, _, err := config.LoadAccountMap(path, home); err == nil || err.Error() != want {
		t.Errorf("LoadAccountMap: error\n%v\nwant\n%s", err, want)
	}
}
