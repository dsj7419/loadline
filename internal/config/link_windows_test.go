package config_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// linkTo makes link lead to the folder target, which has to be there.
func linkTo(t *testing.T, link, target string) {
	t.Helper()
	fspermtest.Junction(t, link, target)
}
