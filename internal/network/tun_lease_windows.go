package network

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Validate and delete through one handle. A later session cannot replace
// the file between the identity check and disposition of the old journal.
func removeMatchingTunLease(dir string, expected tunLease) (err error) {
	path := tunLeasePath(dir)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	defer func() { err = errors.Join(err, f.Close()) }()
	actual, err := decodeTunLease(f)
	if err != nil {
		return err
	}
	if err = matchTunLease(actual, expected); err != nil {
		return err
	}
	deleteFile := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &deleteFile, 1)
}
