package slot

import (
	"context"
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

	"github.com/meschoening/silkpool/internal/exposure"
	"github.com/meschoening/silkpool/internal/node"
)

// makeCache makes target's cache folder on a Mac, in the cache's root
// folder root: the root and target's folder in it, which root owns, mode
// 0711, so the service account may enter them to reach its own folder
// but not list them, as the jobs' output folder is; and that folder,
// data, which the account owns, with its group, mode 0700. The exposure
// check fails closed if the account can list either folder above, or
// read another target's (cacheProbes). A root the operator named must be
// one whose permissions hold (checkCacheRoot).
func (s *Slots) makeCache(root, target string) error {
	uid, gid, err := s.ids(context.Background())
	if err != nil {
		return err
	}
	if root != s.CacheRoot() {
		if err := checkCacheRoot(root); err != nil {
			return err
		}
	}
	data := cacheIn(root, target)
	for _, dir := range []string{root, filepath.Dir(data)} {
		if err := ownedDir(dir, 0, 0, cacheFolderMode); err != nil {
			return err
		}
	}
	return ownedDir(data, uid, gid, 0o700)
}

// makeCacheRoot makes path, the cache's root or a folder beside it that's
// to be renamed into its place, which mustn't be there, root's, mode
// 0711, failing if it appeared meanwhile. The caller has checked the
// root's place (rootAllowed).
func (s *Slots) makeCacheRoot(root string) error {
	if err := os.Mkdir(root, cacheFolderMode); err != nil {
		return err
	}
	return errors.Join(os.Lchown(root, 0, 0), os.Chmod(root, cacheFolderMode))
}

// checkCacheRoot refuses a root the operator named for the cache that
// someone but root could move or replace, or where its permissions don't
// hold:
//
//   - Every folder above it must be a folder, not a link, that root owns
//     and only root may write to, so that nobody but root can swap a link
//     in for the root that its deletion would follow.
//   - The volume it's on mustn't ignore ownership, as macOS mounts an
//     external volume by default: there, every account owns everything,
//     so the account's folder would keep nothing from anyone.
//   - It mustn't be in a folder of the OS's software (exposure.ChangeRoots):
//     the survey would find a folder there the account can enter but not
//     list, which fails every slot closed (ADR 0017).
//
// A root on another volume the account reaches through the volume's top
// folder, which the exposure check then lets it pass through, and keeps
// it off everything else there (exposure.Drive.Way, #510).
func checkCacheRoot(root string) error {
	if slices.ContainsFunc(exposure.ChangeRoots, func(dir string) bool { return root == dir || strings.HasPrefix(root, dir+"/") }) {
		return fmt.Errorf("%s is in a folder of the OS's software, where the exposure check would fail every slot: name a new folder elsewhere, such as /Library/SilkpoolCache", root)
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
			break
		}
	}
	var st unix.Statfs_t
	if err := unix.Statfs(filepath.Dir(root), &st); err != nil {
		return err
	}
	if st.Flags&unix.MNT_IGNORE_OWNERSHIP != 0 {
		return fmt.Errorf("the volume %s ignores ownership, so the cache's permissions wouldn't hold: turn off \"Ignore ownership on this volume\" in its Get Info window in Finder", unix.ByteSliceToString(st.Mntonname[:]))
	}
	return nil
}

// cacheFolderMode is the mode of the cache's root folder and each
// target's folder in it: root's, which the service account may enter but
// not list.
const cacheFolderMode = 0o711

// cacheProbes are the paths in root, the root folder the cache lives in,
// that the read check probes, sorted: root itself and each target's
// folder, which the service account may enter but not list, and the
// folder the jobs use of every target but served, the names of those
// that are the slots' own (servedCache), which no job may reach. Another
// target's folder is deleted before a runner of the new target starts
// (cacheFirst), so the check finds nothing there unless that failed.
// With no root, there's nothing to probe.
func cacheProbes(root string, served ...string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	des, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	probes := []string{root}
	for _, de := range des {
		dir := filepath.Join(root, de.Name())
		probes = append(probes, dir)
		if !slices.Contains(served, de.Name()) {
			probes = append(probes, filepath.Join(dir, "data"))
		}
	}
	slices.Sort(probes)
	return probes, nil
}

// usedAt is when fi was last used: the later of its change and its read.
func usedAt(fi fs.FileInfo) time.Time {
	used := fi.ModTime()
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if a := time.Unix(st.Atimespec.Unix()); a.After(used) {
			used = a
		}
	}
	return used
}

// removeTree deletes path and everything in it, as the reset deletes
// what a job leaves (remover): it never follows a link, clears the user
// flags, such as uchg, that the service account may set on what it owns,
// and fails closed on an entry flagged so that even root can't delete it,
// naming it. Without the account, it clears no flags.
func (s *Slots) removeTree(path string) error {
	uid := -1
	if s.ids != nil {
		if id, _, err := s.ids(context.Background()); err == nil {
			uid = id
		}
	}
	return remover{uid: uid}.removePath(path, false)
}

// checkRoot checks root, a root for the cache, as macOS has it: one the
// operator named must be one whose permissions hold (checkCacheRoot).
func (s *Slots) checkRoot(root string) error {
	if root == s.CacheRoot() {
		return nil
	}
	return checkCacheRoot(root)
}

// ownFolders are Silkpool's own folders, which a reset or clean empties:
// no root the operator names may be in them.
func (s *Slots) ownFolders() ([]string, error) { return []string{s.Root, s.Logs}, nil }

// renameNew renames from to to, failing if anything's at to.
func renameNew(from, to string) error { return unix.RenamexNp(from, to, unix.RENAME_EXCL) }

// tidyContainers is the cache's tidy's part of the containers, which run
// on Linux alone (#380): there's nothing to do.
func (s *Slots) tidyContainers(node.ApplyCache, string) error { return nil }

// containersReady is a slot's preparation's part of its container
// engine, which runs on Linux alone (#380): there's nothing to check.
func (s *Slots) containersReady(node.ApplyCache) error { return nil }
