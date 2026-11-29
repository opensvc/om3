package object

import "github.com/opensvc/om3/v3/core/naming"

// SetCheckStoreEndpoint replaces the endpoint check of the stores of a
// namespace for a test, and returns the function restoring it.
func SetCheckStoreEndpoint(f func(string) error) func() {
	saved := checkStoreEndpoint
	checkStoreEndpoint = func(url string, _ naming.Path, _ []string) error { return f(url) }
	return func() { checkStoreEndpoint = saved }
}
