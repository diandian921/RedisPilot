//go:build !windows

// gate:file permissions-unix
package app

import "os"

func ownerOnly(_ string, info os.FileInfo) bool { return info.Mode().Perm()&0077 == 0 }
