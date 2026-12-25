package cli

import (
	"errors"
	"testing"
)

// The system says why it gives a port to no server, and install passes that
// on: a port Windows reserves needs another answer than a program to stop.
func TestNoServerThereError_SaysWhyThePortTakesNoServer(t *testing.T) {
	const rest = ", so no server can start there, and the Loadline server on port 18291 was left running; " +
		"to move it, set another port in the config, then run loadline install again"
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"reserved":     {err: accessDeniedListenError(18290), want: "the configured port 18290 " + accessDeniedReason + rest},
		"another case": {err: errors.New("no buffer space"), want: "the configured port 18290 cannot be used (no buffer space)" + rest},
	} {
		t.Run(name, func(t *testing.T) {
			if got := noServerThereError(18290, 18291, tt.err).Error(); got != tt.want {
				t.Errorf("noServerThereError() = %q\nwant %q", got, tt.want)
			}
		})
	}
}
