//go:build !linux

package peers

// origin has no portable way to read another process's environment, so the
// manifest alone tells this tool's links from a session's own files.
func origin(int) string { return "" }
