package vartest_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/vartest"
)

func TestSet_LastsUntilTheTestEnds(t *testing.T) {
	variable := "as it was"
	t.Run("a test that sets it twice", func(t *testing.T) {
		for _, value := range []string{"first", "second"} {
			if vartest.Set(t, &variable, value); variable != value {
				t.Errorf("the variable is %q, want %q", variable, value)
			}
		}
	})
	if variable != "as it was" {
		t.Errorf("after the test the variable is %q, want it as it was", variable)
	}
}
