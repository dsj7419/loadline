package cli

import (
	"context"

	"github.com/dsj7419/loadline/internal/accountsetup"
)

// takeAccountSteps is what accounts add and remove take their steps with. Tests
// replace it to have a step fail.
var takeAccountSteps = accountsetup.Apply

// runAccounts adds, lists or removes the accounts that share the main one's
// files.
func runAccounts(context.Context, []string, IO) int { return exitFailure }
