package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/vartest"
)

// Another loadline can make the data directory, or take an empty one away to make it
// anew, at any moment. Here it does so between the first look and the second, where
// there are any: a name that Windows keeps takes none.
func TestDefaultPaths_LoadlineHomeWithAPrefixMayComeAndGoMeanwhile(t *testing.T) {
	makeIt := func(home string) error { return os.Mkdir(home, 0o700) }
	for _, tt := range []struct {
		name, prefix, above string
		there               bool
		change              func(home string) error
		looks               int
	}{
		{name: "made", prefix: `\\.\`, above: ".", change: makeIt, looks: 4},
		{name: "removed", prefix: `\\.\`, above: ".", there: true, change: os.Remove, looks: 4},
		{name: "made anew", prefix: `\\?\`, there: true, change: func(home string) error { return errors.Join(os.Remove(home), makeIt(home)) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "loadline")
			if tt.there {
				if err := makeIt(home); err != nil {
					t.Fatal(err)
				}
			}
			looks := 0
			vartest.Set(t, &follow, func(path string) (fspath.Entry, error) {
				if looks++; looks == 2 {
					if err := tt.change(home); err != nil {
						t.Error(err)
					}
				}
				return fspath.Follow(path)
			})
			// A name that ends in a dot, which Windows drops, is looked at.
			t.Setenv(homeEnv, tt.prefix+filepath.Dir(home)+tt.above+`\loadline`)

			paths, err := DefaultPaths()

			if err != nil || paths.DataDir != home {
				t.Errorf("DefaultPaths = %+v, %v; want the data directory %s", paths, err, home)
			}
			if looks != tt.looks {
				t.Errorf("it took %d looks; want %d", looks, tt.looks)
			}
		})
	}
}
