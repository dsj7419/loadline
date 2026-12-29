package claudecli

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// MinVersion is the oldest Claude Code that Loadline works with. It is the first
// whose claude mcp add-json reads a server from stdin, as AddMCPServer has it do.
var MinVersion = Version{release: [3]int{2, 1, 327}}

// Version is a major, minor and patch number, and the label of a pre-release,
// such as rc.1.
type Version struct {
	release [3]int
	pre     string
}

// leadingVersion matches the version `claude --version` starts with, such as
// 2.1.330 in "2.1.330 (Claude Code)", with its pre-release label if any.
var leadingVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?`)

// PrintVersion returns what `claude --version` prints.
func (e Exec) PrintVersion(ctx context.Context) (string, error) {
	out, err := e.Run(ctx, e.DefaultDir, "--version")
	return string(out), err
}

// ParseVersion returns the version that out, printed by `claude --version`,
// starts with, or false when it holds none.
func ParseVersion(out string) (Version, bool) {
	match := leadingVersion.FindStringSubmatch(strings.TrimSpace(out))
	if match == nil {
		return Version{}, false
	}
	v := Version{pre: match[4]}
	for i, part := range match[1:4] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return Version{}, false
		}
		v.release[i] = n
	}
	return v, true
}

// Supported reports whether v is MinVersion or later. A pre-release of
// MinVersion comes before it.
func (v Version) Supported() bool {
	if c := slices.Compare(v.release[:], MinVersion.release[:]); c != 0 {
		return c > 0
	}
	return v.pre == ""
}

func (v Version) String() string {
	text := fmt.Sprintf("%d.%d.%d", v.release[0], v.release[1], v.release[2])
	if v.pre != "" {
		text += "-" + v.pre
	}
	return text
}
