//go:build !windows

package fileutil

import "syscall"

func canWrite(dir string) bool {
	const writeOK = 2
	return syscall.Access(dir, writeOK) == nil
}
