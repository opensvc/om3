package object

// SetCheckStoreEndpoint replaces the endpoint check of the stores of a
// namespace for a test, and returns the function restoring it.
func SetCheckStoreEndpoint(f func(string) error) func() {
	saved := checkStoreEndpoint
	checkStoreEndpoint = f
	return func() { checkStoreEndpoint = saved }
}
