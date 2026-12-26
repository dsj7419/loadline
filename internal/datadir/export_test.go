package datadir

import "testing"

// OwnedByStranger makes path read as someone else's for the rest of the
// test (ownedByStranger), for the tests outside the package.
func OwnedByStranger(t *testing.T, path string) {
	t.Helper()
	ownedByStranger(t, path)
}

// secured runs Secure and returns its error alone, for the tests that only
// weigh whether it refused.
func secured(dir, top string) error {
	_, err := Secure(dir, top)
	return err
}
