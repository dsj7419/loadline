package browser

import (
	"fmt"
	"io/fs"
	"testing"
)

// linksAt reads each link in links, and no other file.
func linksAt(links map[string]string) func(string) (string, error) {
	return func(path string) (string, error) {
		target, ok := links[path]
		if !ok {
			return "", &fs.PathError{Op: "readlink", Path: path, Err: fs.ErrInvalid}
		}
		return target, nil
	}
}

// chainOf is a chain of count links, from the first path it returns to target.
func chainOf(count int, target string) (first string, links map[string]string) {
	name := func(i int) string { return fmt.Sprintf("/srv/example/links/%d", i) }
	links = map[string]string{name(count): target}
	for i := 1; i < count; i++ {
		links[name(i)] = name(i + 1)
	}
	return name(1), links
}

func TestIsSnap(t *testing.T) {
	longest, longestLinks := chainOf(40, "/snap/bin/chromium")
	tooLong, tooLongLinks := chainOf(41, "/snap/bin/chromium")
	for _, tc := range []struct {
		name, program string
		links         map[string]string
		want          bool
	}{
		{name: "a snap", program: "/snap/bin/chromium", links: map[string]string{"/snap/bin/chromium": "/usr/bin/snap"}, want: true},
		{name: "a snap where snapd has another folder", program: "/var/lib/snapd/snap/bin/chromium", want: true},
		{name: "a link to a snap", program: "/usr/local/bin/browser", links: map[string]string{"/usr/local/bin/browser": "/snap/bin/chromium"}, want: true},
		{name: "a relative link to a snap", program: "/usr/local/bin/browser", links: map[string]string{"/usr/local/bin/browser": "../../../snap/bin/chromium"}, want: true},
		{
			name: "a link to one beside it that leads to a snap", program: "/usr/local/bin/www",
			links: map[string]string{"/usr/local/bin/www": "browser", "/usr/local/bin/browser": "/snap/bin/chromium"}, want: true,
		},
		{name: "a link to the snap command", program: "/srv/example/bin/chromium", links: map[string]string{"/srv/example/bin/chromium": "/usr/bin/snap"}, want: true},
		{name: "a link to another spelling of the snap command", program: "/srv/example/bin/chromium", links: map[string]string{"/srv/example/bin/chromium": "/usr/local/../bin//snap"}, want: true},
		{
			name: "an alternative that leads to a snap", program: "/usr/bin/x-www-browser",
			links: map[string]string{"/usr/bin/x-www-browser": "/etc/alternatives/x-www-browser", "/etc/alternatives/x-www-browser": "/snap/bin/chromium"},
			want:  true,
		},
		{name: "a snap at the end of 40 links", program: longest, links: longestLinks, want: true},
		{name: "a snap at the end of 41 links", program: tooLong, links: tooLongLinks},
		// The snap command confines what it starts. The program inside a snap,
		// started by its own path, runs as any other does.
		{name: "a link to the program inside a snap", program: "/usr/local/bin/brave", links: map[string]string{"/usr/local/bin/brave": "/snap/brave/123/opt/brave.com/brave/brave"}},
		{name: "a folder whose name begins with snap", program: "/snapshots/bin/chrome"},
		{name: "a folder named snap elsewhere", program: "/srv/example/snap/bin/chrome"},
		{name: "a Flatpak", program: "/var/lib/flatpak/exports/bin/com.example.Browser"},
		{name: "a browser from a package", program: "/usr/bin/google-chrome", links: map[string]string{"/usr/bin/google-chrome": "/opt/google/chrome/google-chrome"}},
		{name: "a loop of two links", program: "/srv/example/a", links: map[string]string{"/srv/example/a": "/srv/example/b", "/srv/example/b": "/srv/example/a"}},
		{name: "no program", program: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSnap(tc.program, linksAt(tc.links)); got != tc.want {
				t.Errorf("isSnap(%q) = %v, want %v", tc.program, got, tc.want)
			}
		})
	}
}

func TestSnapMayUse(t *testing.T) {
	for _, tc := range []struct {
		name, home, folder string
		want               bool
	}{
		{name: "a folder in the home directory", home: "/home/example", folder: "/home/example/loadline/browser", want: true},
		{name: "a folder right in the home directory", home: "/home/example", folder: "/home/example/browser", want: true},
		{name: "a folder hidden further down", home: "/home/example", folder: "/home/example/work/.loadline/browser", want: true},
		{name: "a folder hidden at the top", home: "/home/example", folder: "/home/example/.local/state/loadline/browser"},
		{name: "a hidden folder right in the home directory", home: "/home/example", folder: "/home/example/.browser"},
		{name: "the folder of the snaps", home: "/home/example", folder: "/home/example/snap/loadline/browser"},
		{name: "the user's programs", home: "/home/example", folder: "/home/example/bin/loadline/browser"},
		{name: "a name that begins with snap", home: "/home/example", folder: "/home/example/snapshots/browser", want: true},
		{name: "a name that begins with bin", home: "/home/example", folder: "/home/example/binaries/browser", want: true},
		{name: "a folder named snap further down", home: "/home/example", folder: "/home/example/work/snap/browser", want: true},
		{name: "a folder outside the home directory", home: "/home/example", folder: "/srv/example/loadline/browser"},
		{name: "another home directory that begins the same", home: "/home/example", folder: "/home/example2/loadline/browser"},
		{name: "the home directory itself", home: "/home/example", folder: "/home/example"},
		{name: "the root as the home directory", home: "/", folder: "/srv/example/loadline/browser"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := snapMayUse(tc.home, tc.folder); got != tc.want {
				t.Errorf("snapMayUse(%q, %q) = %v, want %v", tc.home, tc.folder, got, tc.want)
			}
		})
	}
}
