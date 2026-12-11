package slot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/winaccount"
	"github.com/meschoening/silkpool/internal/winacl"
	"github.com/meschoening/silkpool/internal/winexposure"
)

// makeCache makes target's cache folder on Windows: the cache's root,
// root, Root\cache unless the operator named another, and target's
// folder in it, each the agent's and the Administrators' alone,
// protected from what's above, so nothing a data drive's root grants
// (Authenticated Users may change it, by default) reaches them, but for
// the service account passing through and reading their attributes, so
// it reaches data by its path whether its token bypasses traverse
// checking or not (ADR 0023), and can stat each folder on the way
// (traverseOnly); and
// that folder, data, which also gives the service account full
// control, inherited by what its jobs make there. So the account reaches data by its path
// without seeing anything else in the root. None may be a link or a
// junction. A folder already there gets its descriptor again only if
// it differs, since giving data one again would rewrite the DACL of
// everything in it.
//
// A root it makes must be on a fixed drive whose file system keeps
// ACLs, NTFS or ReFS, below a folder that's there, and must be where its
// path says, with no junction or link on the way (checkCacheRoot).
func (s *Slots) makeCache(root, target string) error {
	sid, err := s.serviceSID()
	if err != nil {
		return err
	}
	agent, err := agentSID()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		if err := checkCacheRoot(root); err != nil {
			return err
		}
	}
	data := cacheIn(root, target)
	for _, f := range []struct {
		path            string
		full, traversed string
	}{
		{root, "", sid},
		{filepath.Dir(data), "", sid},
		{data, sid, ""},
	} {
		if err := cacheFolderAt(f.path, agent, f.full, f.traversed); err != nil {
			return err
		}
	}
	return winexposure.CheckWhere(root)
}

// checkCacheRoot refuses root, a cache's root about to be made, unless
// it's on a fixed drive with ACLs, below a folder that's there and is
// where its path says. A removable, network or FAT drive can't keep the
// account out of what isn't its own.
func checkCacheRoot(root string) error {
	vol := filepath.VolumeName(root)
	if vol == "" || len(vol) != 2 || vol[1] != ':' {
		return fmt.Errorf("%s isn't on a lettered drive of this machine's", root)
	}
	drive, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return err
	}
	if t := windows.GetDriveType(drive); t != windows.DRIVE_FIXED {
		return fmt.Errorf("%s isn't a fixed drive of this machine's", vol)
	}
	var fsName [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumeInformation(drive, nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
		return fmt.Errorf("can't read what file system %s has: %w", vol, err)
	}
	if name := windows.UTF16ToString(fsName[:]); name != "NTFS" && name != "ReFS" {
		return fmt.Errorf("%s's file system is %s, which keeps no permissions: the cache needs NTFS or ReFS", vol, name)
	}
	parent := filepath.Dir(root)
	if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
		return fmt.Errorf("the folder %s, for the cache's folder to be made in, isn't there", parent)
	}
	return winexposure.CheckWhere(parent)
}

// traverseOnly is what a cache's folder above data gives the service
// account: passing through it and reading its attributes, but not
// listing it. Node's fs.realpath, which its module loader uses, lstats
// every folder on a path, and libuv's lstat opens each for its
// attributes. Without listing the folder above, which would grant that
// too, the account needs the right on the folder itself (#433).
const traverseOnly = windows.SYNCHRONIZE | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES

// cacheFolderAt makes the folder path, the agent's, giving full control,
// inherited, to the agent, the Administrators and full, if it's set, and
// traverseOnly, on this folder alone, to traversed, if it's set, or
// gives it that descriptor again if it differs.
func cacheFolderAt(path, agent, full, traversed string) error {
	sids := []string{agent, "BA"}
	if fullAlready(full, agent) {
		full = ""
	}
	if full != "" {
		sids = append(sids, full)
	}
	sd, err := cacheDescriptor(agent, full, traversed)
	if err != nil {
		return err
	}
	switch err := makeFolder(path, sd); {
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS):
	case err != nil:
		return fmt.Errorf("can't make %s: %w", path, err)
	default:
		return nil
	}
	if err := plainFolderAt(path); err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	var entries []winacl.Entry
	for _, s := range sids {
		e := winacl.Entry{Mask: windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff, Flags: windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE}
		if s == "BA" {
			e.SID = winacl.WellKnown(windows.WinBuiltinAdministratorsSid)
		} else if e.SID, err = windows.StringToSid(s); err != nil {
			return err
		}
		entries = append(entries, e)
	}
	if traversed != "" {
		sid, err := windows.StringToSid(traversed)
		if err != nil {
			return err
		}
		entries = append(entries, winacl.Entry{SID: sid, Mask: traverseOnly})
	}
	have, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err == nil && winacl.Check(have, owner, entries) == nil {
		return nil
	}
	if err := secure(path, sd); err != nil {
		return fmt.Errorf("can't secure %s: %w", path, err)
	}
	return nil
}

// fullAlready reports whether sid has full control of a cache's folder
// already, as the agent or one of the Administrators: as a test runs
// it, the account is the agent's own, or the Administrators, who own
// what SYSTEM makes. Windows keeps one entry for a SID named twice.
func fullAlready(sid, agent string) bool {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return false
	}
	a, err := windows.StringToSid(agent)
	return err == nil && s.Equals(a) || s.Equals(winacl.WellKnown(windows.WinBuiltinAdministratorsSid))
}

// cacheDescriptor is the descriptor cacheFolderAt gives a folder.
func cacheDescriptor(agent, full, traversed string) (*windows.SECURITY_DESCRIPTOR, error) {
	sddl := "O:" + agent + "D:P(A;OICI;FA;;;" + agent + ")(A;OICI;FA;;;BA)"
	if full != "" && !fullAlready(full, agent) {
		sddl += "(A;OICI;FA;;;" + full + ")"
	}
	if traversed != "" {
		sddl += fmt.Sprintf("(A;;0x%x;;;%s)", traverseOnly, traversed)
	}
	return windows.SecurityDescriptorFromString(sddl)
}

// makeCacheRoot makes path, the cache's root or a folder beside it that's
// to be renamed into its place, which mustn't be there, with the
// descriptor makeCache gives the root, failing if a folder appeared
// there meanwhile. The caller has checked the root's place
// (rootAllowed).
func (s *Slots) makeCacheRoot(root string) error {
	sid, err := s.serviceSID()
	if err != nil {
		return err
	}
	agent, err := agentSID()
	if err != nil {
		return err
	}
	sd, err := cacheDescriptor(agent, "", sid)
	if err != nil {
		return err
	}
	if err := makeFolder(root, sd); err != nil {
		return fmt.Errorf("can't make %s: %w", root, err)
	}
	return winexposure.CheckWhere(root)
}

// cacheProbes returns what the read check looks at in the cache's root,
// the one Silkpool made: the root itself, each target's folder, and
// what's in each, but the folders served now, the slots' own. The
// account may read none of them: a hit there stays one, unguarded
// (guard).
func (s *Slots) cacheProbes() ([]string, error) {
	root := s.madeRoot()
	if root == "" {
		return nil, nil
	}
	served := s.served()
	targets, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	probes := []string{root}
	for _, t := range targets {
		p := filepath.Join(root, t.Name())
		probes = append(probes, p)
		if !t.IsDir() {
			continue
		}
		in, err := os.ReadDir(p)
		if err != nil {
			return nil, err
		}
		for _, e := range in {
			q := filepath.Join(p, e.Name())
			if !slices.ContainsFunc(served, func(c servedCache) bool { return samePath(q, c.folder) }) {
				probes = append(probes, q)
			}
		}
	}
	return probes, nil
}

// usedAt is when fi was last used: the later of its change and, where
// the volume keeps it, its read.
func usedAt(fi fs.FileInfo) time.Time {
	used := fi.ModTime()
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		if a := time.Unix(0, d.LastAccessTime.Nanoseconds()); a.After(used) {
			used = a
		}
	}
	return used
}

// removeTree deletes path and everything in it, as the agent, with its
// backup and restore privileges, so that nothing a job left there, a
// read-only file or a DACL that shuts the agent out, stops it. It never
// follows a junction or a link, and refuses a path that a junction or a
// link on its way leads elsewhere (winexposure.RemoveAll).
func (s *Slots) removeTree(path string) error { return winexposure.RemoveAll(path) }

// folderID names the folder at path, as only that folder is named
// (winexposure.FolderID).
func folderID(path string) (string, error) { return winexposure.FolderID(path) }

// checkRoot checks root, a root for the cache, as Windows has it
// (checkCacheRoot).
func (s *Slots) checkRoot(root string) error { return checkCacheRoot(root) }

// ownFolders are Silkpool's own folders, which a reset or clean empties,
// and the service account's profile, wherever it's registered, which the
// clean deletes: no root the operator names may be in them.
//
// A profile that can't be looked up fails it, rather than let a root in
// the profile through; an account with no profile registered has none.
func (s *Slots) ownFolders() ([]string, error) {
	own := []string{s.Root, s.Logs}
	sid, err := winaccount.ReadRecord(s.accountRecord())
	if err != nil {
		return nil, fmt.Errorf("can't read the service account: %w", err)
	}
	if sid == "" {
		// No service account yet: no profile of its.
		return own, nil
	}
	profile, err := s.profileOf(sid)
	if err != nil {
		return nil, fmt.Errorf("can't read where the service account's profile is: %w", err)
	}
	if profile != "" {
		own = append(own, profile)
	}
	return own, nil
}

// renameNew renames from to to, failing if anything's at to.
func renameNew(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(f, t, 0)
}

// removeFolderIf deletes path, an empty folder, if its identity is id,
// checking and deleting through one handle (winexposure.RemoveFolderIf).
func removeFolderIf(path, id string) error { return winexposure.RemoveFolderIf(path, id) }

// tidyContainers is the cache's tidy's part of the containers, which run
// on Linux alone (#380): there's nothing to do.
func (s *Slots) tidyContainers(node.ApplyCache, string) error { return nil }

// containersReady is a slot's preparation's part of its container
// engine, which runs on Linux alone (#380): there's nothing to check.
func (s *Slots) containersReady(node.ApplyCache) error { return nil }
