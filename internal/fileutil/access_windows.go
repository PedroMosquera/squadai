package fileutil

// canWrite cannot tell on Windows, so there a write may still fail.
func canWrite(string) bool { return true }
