package main

import (
	"os"
	"syscall"
)

var reopenFile = syscall.NewLazyDLL("kernel32.dll").NewProc("ReOpenFile")

// Reopen the same rooted file with share-read only. Refuse an active SMB
// writer and prevent replacement or writes until verification is complete.
func openOriginal(root *os.Root, path string) (*os.File, error) {
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h, _, err := reopenFile.Call(f.Fd(), syscall.GENERIC_READ, syscall.FILE_SHARE_READ, 0)
	if syscall.Handle(h) == syscall.InvalidHandle {
		return nil, err
	}
	return os.NewFile(h, f.Name()), nil
}
