package slot

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// folders makes the folders above slot n's runner root: Root/slots,
// root's, mode 0755, and the slot's folder, locked to the service
// account (lockedDir), which must be there (PrepareAccount).
func (s *Slots) folders(n int) error {
	a, err := s.owner()
	if err != nil {
		return err
	}
	if a.name == "" || a.gid < 0 {
		return errors.New("there's no service account to make the slot's folder for")
	}
	if err := s.makeRoot(); err != nil {
		return err
	}
	if err := ownedDir(filepath.Dir(s.Folder(n)), 0, 0, 0o755); err != nil {
		return err
	}
	return lockedDir(s.Folder(n), a.gid)
}

// lockedDir makes dir, if it isn't there, root's and gid's, the service
// account's own group's, mode 0750, with no ACL (#427). Every folder a
// slot's units may write is right in such a folder (Root, a slot's
// folder, its engine's folder, a target's folder of the cache), so no
// other account reaches what a job leaves there, such as a set-user-ID
// file in a folder it opened up, even through a folder it held open
// before the lock. An ACL, such as one inherited from a default ACL
// above, could let another account through whatever the mode says.
func lockedDir(dir string, gid int) error {
	if err := ownedDir(dir, 0, gid, 0o750); err != nil {
		return err
	}
	for _, acl := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		if err := unix.Removexattr(dir, acl); err != nil && !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.EOPNOTSUPP) {
			return err
		}
	}
	return nil
}
