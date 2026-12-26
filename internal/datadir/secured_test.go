package datadir_test

import "github.com/dsj7419/loadline/internal/datadir"

// secured runs Secure and returns its error alone, for the tests that only
// weigh whether it refused.
func secured(dir, top string) error {
	_, err := datadir.Secure(dir, top)
	return err
}
