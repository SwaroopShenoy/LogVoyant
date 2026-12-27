package server

// private is always true: the temp directory is per-user on Windows.
func private(string) bool { return true }
