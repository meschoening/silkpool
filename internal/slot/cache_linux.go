package slot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// makeCache makes target's cache folder on Linux: the cache's root
// folder root, which root owns, mode 0755, and target's folder in it,
// locked to the service account (lockedDir), and that folder, data,
// which the account owns, mode 0700. Each slot's unit hides every other
// target's folder, and may write only to its own (hidden). A root the
// operator named must be one the units can reach (checkCacheRoot).
func (s *Slots) makeCache(root, target string) error {
	a, err := s.owner()
	if err != nil {
		return err
	}
	if a.name == "" {
		return errors.New("there's no service account to own the cache's folder")
	}
	if root != s.CacheRoot() {
		if err := checkCacheRoot(root); err != nil {
			return err
		}
	}
	data := cacheIn(root, target)
	if err := ownedDir(root, 0, 0, 0o755); err != nil {
		return err
	}
	if err := lockedDir(filepath.Dir(data), a.gid); err != nil {
		return err
	}
	return ownedDir(data, a.uid, a.gid, 0o700)
}

// makeCacheRoot makes path, the cache's root or a folder beside it that's
// to be renamed into its place, which mustn't be there, root's, mode
// 0755, failing if it appeared meanwhile. The caller has checked the
// root's place (rootAllowed).
func (s *Slots) makeCacheRoot(root string) error {
	if err := os.Mkdir(root, 0o755); err != nil {
		return err
	}
	return errors.Join(os.Lchown(root, 0, 0), os.Chmod(root, 0o755))
}

// cacheParents are the OS folders a root the operator names for the
// cache may be in: a slot's unit sees them, read-only, where it hides
// every other folder at the top of the file system, and the homes.
var cacheParents = []string{"/opt", "/var"}

// checkCacheRoot refuses a root the operator named for the cache that a
// slot's unit couldn't reach, outside cacheParents, or that someone but
// root could move or replace: every folder above it must be a folder,
// not a link, that root owns and only root may write to. Then nobody but
// root can swap a link in for the root that its deletion would follow.
// Every account must be able to pass through them, as the service
// account's jobs do.
func checkCacheRoot(root string) error {
	if !slices.ContainsFunc(cacheParents, func(p string) bool { return strings.HasPrefix(root, p+"/") }) {
		return fmt.Errorf("%s isn't in /var or /opt, where a slot can reach it: mount the disk there, such as at /var/cache/silkpool", root)
	}
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		fi, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		st, _ := fi.Sys().(*syscall.Stat_t)
		if !fi.IsDir() || st == nil || st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s must be a folder that only root may change, not a link, to hold the cache", dir)
		}
		if fi.Mode().Perm()&0o001 == 0 {
			return fmt.Errorf("%s must let every account pass through it, so that the slots reach the cache", dir)
		}
		if dir == "/" {
			return nil
		}
	}
}

// usedAt is when fi was last used: the later of its change and, as
// relatime keeps it, its read.
func usedAt(fi fs.FileInfo) time.Time {
	used := fi.ModTime()
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if a := time.Unix(st.Atim.Unix()); a.After(used) {
			used = a
		}
	}
	return used
}

// removeTree deletes path and everything in it, never following a link.
// Root may delete whatever the service account leaves: the account can't
// make a file immutable.
func (s *Slots) removeTree(path string) error { return os.RemoveAll(path) }

// checkRoot checks root, a root for the cache, as Linux has it: one the
// operator named must be one the units can reach (checkCacheRoot).
func (s *Slots) checkRoot(root string) error {
	if root == s.CacheRoot() {
		return nil
	}
	return checkCacheRoot(root)
}

// ownFolders are Silkpool's own folders, which a slot's unit hides or a
// reset or clean empties: no root the operator names may be in them.
func (s *Slots) ownFolders() ([]string, error) {
	return append([]string{s.Root, s.Logs}, s.Hidden...), nil
}

// renameNew renames from to to, failing if anything's at to.
func renameNew(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}
