//go:build !windows

// Package privatefile applies and checks per-user state permissions.
package privatefile

import "os"

func Secure(path string, mode os.FileMode) error { return os.Chmod(path, mode) }

func IsPrivate(_ string, info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0
}
