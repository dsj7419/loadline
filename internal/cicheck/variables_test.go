package cicheck

import (
	"io/fs"
	"os"
	"path"
	"regexp"
	"strconv"
	"testing"
)

// onlyWith matches a test that runs only with a variable, and picks out the
// variable as the call writes it.
var onlyWith = regexp.MustCompile(`skiptest\.OnlyWith\([^,]+, ([^,]+),`)

func TestVariables_AreSetInCI(t *testing.T) {
	repo := os.DirFS("../..")
	ci, err := fs.ReadFile(repo, ".github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	err = fs.WalkDir(repo, "internal", func(file string, _ fs.DirEntry, err error) error {
		if err != nil || path.Ext(file) != ".go" {
			return err
		}
		if path.Dir(file) == "internal/skiptest" {
			return nil // Its own test sets the variable it asks for.
		}
		source, err := fs.ReadFile(repo, file)
		for _, call := range onlyWith.FindAllSubmatch(source, -1) {
			found++
			name, notWritten := strconv.Unquote(string(call[1]))
			set := regexp.MustCompile(`(?m)^[^#\n]*\b` + regexp.QuoteMeta(name) + `(: |=)\S`)
			if notWritten != nil || !set.Match(ci) {
				t.Errorf("%s: no step of ci.yml sets %s, so CI skips the test: set it there, and write its name in the call", file, call[1])
			}
		}
		return err
	})
	if err != nil || found == 0 {
		t.Errorf("found %d calls of skiptest.OnlyWith (%v): if there are none any more, take this test away", found, err)
	}
}
