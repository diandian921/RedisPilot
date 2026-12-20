package app

import "golang.org/x/sys/unix"

func swapConfig(staged, path string) (string, error) {
	return staged, unix.RenameatxNp(unix.AT_FDCWD, staged, unix.AT_FDCWD, path, unix.RENAME_SWAP)
}
