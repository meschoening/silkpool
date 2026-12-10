package winexposure

import (
	"errors"
	"fmt"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FolderID names the folder at path, not a reparse point there, as only
// that folder is named (HandleID). A folder put in its place, or another
// drive given its letter, has another.
func FolderID(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return HandleID(h, path)
}

// errNotFolder is what's there when it isn't a folder, or is a reparse
// point.
var errNotFolder = errors.New("it isn't a folder")

// HandleID names the folder h is open on, path, by its volume's serial
// number and its 128-bit file ID (fileIDInfo), which, unlike the 64-bit
// file index, ReFS keeps unique, failing unless it's a folder, not a
// reparse point.
func HandleID(h windows.Handle, path string) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", fmt.Errorf("%s: %w", path, errNotFolder)
	}
	var id fileIDInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x:%x", id.VolumeSerialNumber, id.FileID), nil
}

// RemoveFolderIf deletes path, an empty folder, if its identity is id
// (HandleID), checking and deleting through one handle, not following a
// reparse point, so what it deletes is what it checked: never a folder
// put in its place meanwhile. Windows deletes a folder only while it's
// empty. Nothing there fails with fs.ErrNotExist; another folder there,
// or one with something in it, with ErrLeft.
func RemoveFolderIf(path, id string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return fs.ErrNotExist
		}
		return err
	}
	defer windows.CloseHandle(h)
	// Only what shows it isn't that folder leaves it for good: a failure
	// to read what it is may pass, and is tried again.
	now, err := HandleID(h, path)
	switch {
	case errors.Is(err, errNotFolder):
		return fmt.Errorf("%s: %w", path, ErrLeft)
	case err != nil:
		return err
	case now != id:
		return fmt.Errorf("%s: %w", path, ErrLeft)
	}
	// FILE_DISPOSITION_INFO: delete the folder once the handle closes.
	deleteFile := uint32(1)
	err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&deleteFile)), 4)
	if errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
		return fmt.Errorf("%s: %w", path, ErrLeft)
	}
	return err
}
