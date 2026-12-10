//go:build unix

package slot

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// folderID names the folder at path, not a link, as only that folder is
// named: its device and inode. A folder put in its place, or another
// disk mounted there, has another.
func folderID(path string) (string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok {
		return "", errors.New(path + " isn't a folder")
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}

// removeFolderIf deletes path, an empty folder, if its identity is id
// (folderID). The cache's root's folder above it is one only root may
// change (checkCacheRoot, or Silkpool's own), so nobody can put another
// folder in its place between the check and the removal.
func removeFolderIf(path, id string) error {
	now, err := folderID(path)
	if err != nil {
		return err
	}
	if now != id {
		return fmt.Errorf("%s isn't the folder Silkpool made, so it's left", path)
	}
	return os.Remove(path)
}
