package winexposure

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// removeAccess is what RemoveAll opens each entry with: to read its
// attributes, to change them where the file system has no POSIX deletes,
// and to delete it.
const removeAccess = windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.FILE_WRITE_ATTRIBUTES

// fileNameNormalized and volumeNameDOS are GetFinalPathNameByHandle's
// flags for a path as Windows names it in full, with its drive letter,
// which golang.org/x/sys/windows doesn't name.
const (
	fileNameNormalized = 0x0
	volumeNameDOS      = 0x0
)

// RemoveAll deletes path and everything in it, whoever made it: the
// node's cache, which any slot's jobs filled (#381). Unlike Sweep, it
// doesn't ask who owns what, since everything there is Silkpool's to
// delete. A path that's gone is nothing to delete.
//
// It acts as LocalSystem, with SeBackupPrivilege and SeRestorePrivilege
// enabled on its own thread, so neither a DACL the service account set
// on what it made, shutting LocalSystem out, nor a read-only attribute
// stops it. It never follows a reparse point: a junction or a link a job
// made is deleted itself, and what it leads to is left. It opens path's
// folder first, and refuses one that a junction or a link on its way
// leads elsewhere (CheckWhere), then opens path from that folder, so
// nothing put in place of a folder on the way meanwhile can lead it
// elsewhere either. It deletes what it can, and returns every failure.
// The caller deletes only while every slot is idle, so no job holds a
// file open meanwhile.
func RemoveAll(path string) error {
	path = filepath.Clean(path)
	dir, name := filepath.Dir(path), filepath.Base(path)
	if dir == path || !filepath.IsAbs(path) {
		return fmt.Errorf("%s isn't something in a folder, to delete", path)
	}
	return onThread(0, func(*thread) error {
		d, err := openPath(dir, windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES)
		if gone(err) {
			return nil
		}
		if err != nil {
			return &os.PathError{Op: "open", Path: dir, Err: err}
		}
		defer windows.CloseHandle(d)
		if err := where(d, dir); err != nil {
			return err
		}
		h, err := openAt(d, name, removeAccess, 0)
		if gone(err) {
			return nil
		}
		if err != nil {
			return &os.PathError{Op: "open", Path: path, Err: err}
		}
		return removeOpen(h, path)
	})
}

// CheckWhere refuses path unless it's a folder or a file, not a
// junction, a link or a mount point, and is where its path says: no
// junction, link or mount point on its way leads it elsewhere. It acts
// as LocalSystem, as RemoveAll does.
func CheckWhere(path string) error {
	return onThread(0, func(*thread) error {
		h, err := openPath(path, windows.FILE_READ_ATTRIBUTES)
		if err != nil {
			return &os.PathError{Op: "open", Path: path, Err: err}
		}
		defer windows.CloseHandle(h)
		return where(h, path)
	})
}

// where refuses what h is open on, at path, if it's a reparse point or
// isn't where path says, as Windows names both in full.
func where(h windows.Handle, path string) error {
	id, err := identify(h)
	if err != nil {
		return &os.PathError{Op: "read", Path: path, Err: err}
	}
	if id.reparse() {
		return fmt.Errorf("%s is a junction, a link or a mount point", path)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
	if err != nil || int(n) >= len(buf) {
		return &os.PathError{Op: "find where it is", Path: path, Err: cmpErr(err, windows.ERROR_INSUFFICIENT_BUFFER)}
	}
	got := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	if want := longName(path); !strings.EqualFold(filepath.Clean(got), want) {
		return fmt.Errorf("%s leads to %s, through a junction, a link or a mount point on its way", path, got)
	}
	return nil
}

// cmpErr returns err if it's set, and otherwise or.
func cmpErr(err, or error) error {
	if err != nil {
		return err
	}
	return or
}

// longName is path cleaned, with each short name in it long, as Windows
// names a folder's final path, if it's there.
func longName(path string) string {
	path = filepath.Clean(strings.TrimPrefix(path, `\\?\`))
	p, err := windows.UTF16FromString(long(path))
	if err != nil {
		return path
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if n, err := windows.GetLongPathName(&p[0], &buf[0], uint32(len(buf))); err == nil && n > 0 && int(n) < len(buf) {
		return filepath.Clean(strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`))
	}
	return path
}

// removeOpen deletes what h is open on, at path, with everything in it
// if it's a folder that's no reparse point, and closes h.
func removeOpen(h windows.Handle, path string) error {
	defer windows.CloseHandle(h)
	id, err := identify(h)
	if err != nil {
		return &os.PathError{Op: "read", Path: path, Err: err}
	}
	if id.folder() {
		if err := emptyAll(h, path); err != nil {
			return err
		}
	}
	if err := deleteOpen(h); err != nil && !gone(err) {
		return &os.PathError{Op: "delete", Path: path, Err: err}
	}
	return nil
}

// emptyAll deletes everything in the folder h is open on, at path.
func emptyAll(h windows.Handle, path string) error {
	l, err := reopen(h, windows.FILE_LIST_DIRECTORY, windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if err != nil {
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(l), path)
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return &os.PathError{Op: "list", Path: path, Err: err}
	}
	var errs []error
	for _, e := range entries {
		p := Join(path, e.Name())
		c, err := openAt(l, e.Name(), removeAccess, 0)
		switch {
		case gone(err):
		case err != nil:
			errs = append(errs, &os.PathError{Op: "open", Path: p, Err: err})
		default:
			if err := removeOpen(c, p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
