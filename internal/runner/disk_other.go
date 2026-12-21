//go:build !unix

package runner

// freeSpace is not implemented off Unix; the runner only runs on Linux servers.
func freeSpace(string) (int64, bool) { return 0, false }
