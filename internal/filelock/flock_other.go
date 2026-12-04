//go:build !unix

package filelock

// Lock is a no-op on platforms without flock.
func Lock(string) (func(), error) { return func() {}, nil }
