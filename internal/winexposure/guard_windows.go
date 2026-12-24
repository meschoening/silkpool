package winexposure

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// errNoDACL is a folder with no DACL, or a NULL one, which lets anyone
// do anything: a denial put in its stead would let no one do anything,
// so the guard leaves it.
var errNoDACL = errors.New("it has no DACL")

// put puts g's entry for sid first in the DACL of what h is open on
// (withGuard), unless it's first there already. h must be open with
// READ_CONTROL and WRITE_DAC. It sets that file or folder's DACL alone,
// through its handle, so nothing below it is changed, and no reparse
// point is followed.
func put(h windows.Handle, sid *windows.SID, g guard) error {
	return editDACL(h, func(acl []byte) ([]byte, bool, error) { return withGuard(acl, sidBytes(sid), g) })
}

// GuardReads puts the read guard for the account a's token on each of
// paths, the files and folders the read check found it could read
// (ADR 0020), telling note first. It acts as LocalSystem, with
// SeRestorePrivilege, opening each path as it is, never following a
// reparse point at its end: a reparse point, or a path that's gone or
// that it can't open, it leaves, and so does a file or folder with no
// DACL, which the read check then finds again. It returns those whose
// volume it found can't be written to, which makes it an open drive
// (ADR 0027). One off the system drive, whose root is system, such as
// C:\, it tells note by its volume path, as the handle it guards through
// names it, so the uninstall finds a removable drive's guard whatever
// letter the drive has then.
func GuardReads(ctx context.Context, a Account, paths []string, system string, note func(Place) error) (readOnly []string, err error) {
	user, err := tokenUser(a.Token)
	if err != nil {
		return nil, err
	}
	err = onThread(0, func(*thread) error {
		for _, p := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch err := guardRead(p, user, system, note); {
			case writeProtected(err):
				readOnly = append(readOnly, p)
			case err != nil:
				return err
			}
		}
		return nil
	})
	return readOnly, err
}

// writeProtected reports whether err says a volume can't be written to.
func writeProtected(err error) bool {
	return isAny(err, windows.ERROR_WRITE_PROTECT, windows.STATUS_MEDIA_WRITE_PROTECTED)
}

func guardRead(path string, user *windows.SID, system string, note func(Place) error) error {
	h, err := openPath(path, windows.READ_CONTROL|windows.WRITE_DAC)
	switch {
	case gone(err), blocked(err):
		return nil
	case writeProtected(err):
		return err
	case err != nil:
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	// A drive pulled out once it's open takes what's on it away, which
	// it leaves, as it leaves a path that's gone.
	off := !Under(path, system)
	id, err := identify(h)
	if off && gone(err) {
		return nil
	}
	if err != nil {
		return &os.PathError{Op: "read", Path: path, Err: err}
	}
	if id.reparse() {
		return nil
	}
	recorded := path
	if off {
		if recorded, err = volumePathOf(h); gone(err) {
			return nil
		} else if err != nil {
			return &os.PathError{Op: "read the volume path of", Path: path, Err: err}
		}
	}
	if err := note(Place{Path: recorded, Volume: id.volume, ID: id.id}); err != nil {
		return err
	}
	g := readGuardFile
	if id.folder() {
		g = readGuardFolder
	}
	err = put(h, user, g)
	if writeProtected(err) {
		return err
	}
	if off && gone(err) {
		return nil
	}
	return guardErr(err, path)
}

// GuardPlaces puts the write guard for the account a's token again on
// each of places the account can create entries in, the shared places in
// the folders of the OS's software a survey found, telling note first,
// as a check finds them:
// a program may have set its folder's DACL again since the survey
// guarded it (ADR 0020). It returns those the account can still create
// entries in, or that it couldn't show it can't: a place that's gone it
// leaves out, and one with another folder in its stead, by its volume
// serial number and file ID, it keeps, for the next survey to work out.
// With moved, the places are only ones guarded once, and a folder put in
// one's stead since, as an upgrade puts one, it keeps only if the
// account can create entries in it, or it can't tell, without guarding
// it: the path may lead elsewhere now, through a folder above put in
// another's stead, so only the next survey's walk guards it.
func GuardPlaces(ctx context.Context, a Account, places []Place, moved bool, note func(Place) error) ([]Place, error) {
	user, err := tokenUser(a.Token)
	if err != nil {
		return nil, err
	}
	var still []Place
	err = onThread(a.Token, func(t *thread) error {
		for _, p := range places {
			if err := ctx.Err(); err != nil {
				return err
			}
			kept, err := guardPlace(t, p, user, moved, note)
			if err != nil {
				return err
			}
			if kept {
				still = append(still, p)
			}
		}
		return nil
	})
	return still, err
}

func guardPlace(t *thread, p Place, user *windows.SID, moved bool, note func(Place) error) (bool, error) {
	h, err := openPath(p.Path, windows.FILE_READ_ATTRIBUTES)
	switch {
	case gone(err):
		return false, nil
	case blocked(err):
		return true, nil
	case err != nil:
		return false, &os.PathError{Op: "open", Path: p.Path, Err: err}
	}
	defer windows.CloseHandle(h)
	id, err := identify(h)
	if err != nil {
		return false, &os.PathError{Op: "read", Path: p.Path, Err: err}
	}
	if !id.folder() {
		return !moved, nil
	}
	if id.volume != p.Volume || id.id != p.ID {
		if !moved {
			return true, nil
		}
		granted, err := t.granted(h)
		return err != nil && !gone(err) || granted&creates != 0, nil
	}
	granted, err := t.granted(h)
	switch {
	case gone(err):
		return false, nil
	case blocked(err):
		return true, nil
	case err != nil:
		return false, &os.PathError{Op: "check the account's access to", Path: p.Path, Err: err}
	}
	if granted&creates == 0 {
		return false, nil
	}
	if err := note(Place{Path: p.Path, Volume: id.volume, ID: id.id}); err != nil {
		return false, err
	}
	// The very folder, opened again to set its DACL.
	g, err := reopen(h, windows.READ_CONTROL|windows.WRITE_DAC, windows.FILE_DIRECTORY_FILE)
	switch {
	case gone(err):
		return false, nil
	case blocked(err):
		return true, nil
	case err != nil:
		return false, &os.PathError{Op: "open", Path: p.Path, Err: err}
	}
	err = guardErr(put(g, user, writeGuard), p.Path)
	windows.CloseHandle(g)
	if err != nil {
		return false, err
	}
	granted, err = t.granted(h)
	switch {
	case gone(err):
		return false, nil
	case blocked(err):
		return true, nil
	case err != nil:
		return false, &os.PathError{Op: "check the account's access to", Path: p.Path, Err: err}
	}
	return granted&creates != 0, nil
}

// guardErr is err, the error of putting a guard on path, but nil for
// one that has no DACL to put it in, or whose DACL can't take it: the
// check finds it again.
func guardErr(err error, path string) error {
	if err == nil || errors.Is(err, errNoDACL) || errors.Is(err, errBadACL) {
		return nil
	}
	return &os.PathError{Op: "deny the account access to", Path: path, Err: err}
}

// tokenUser is the SID of t's user, whom a guard denies.
func tokenUser(t windows.Token) (*windows.SID, error) {
	u, err := t.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("reading the account's token: %w", err)
	}
	return u.User.Sid, nil
}

// editDACL sets the DACL of what h is open on to edit's, if it says to,
// keeping whether it's protected from inheritance and whether it was
// inherited automatically as they were. Windows keeps the latter only
// if it's asked to (SE_DACL_AUTO_INHERIT_REQ), which leaves the DACL's
// inherited entries as they are: edit changes only its explicit ones.
func editDACL(h windows.Handle, edit func(acl []byte) ([]byte, bool, error)) error {
	return storeDACL(h, edit, true)
}

// editInherited is editDACL for an edit that may take inherited entries
// away, as the copies of a guard below it, which it sets as edit gives
// them: asked to keep the DACL inherited automatically, Windows would
// keep the inherited entries it had, whatever edit took away (#512).
func editInherited(h windows.Handle, edit func(acl []byte) ([]byte, bool, error)) error {
	return storeDACL(h, edit, false)
}

// storeDACL is editDACL, asking Windows to keep the DACL inherited
// automatically only with autoInherit.
func storeDACL(h windows.Handle, edit func(acl []byte) ([]byte, bool, error), autoInherit bool) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && dacl == nil {
		return errNoDACL
	}
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	old := unsafe.Slice((*byte)(unsafe.Pointer(dacl)), 8)
	acl, changed, err := edit(unsafe.Slice((*byte)(unsafe.Pointer(dacl)), aclSize(old)))
	if err != nil || !changed {
		return err
	}
	// The ACL must be DWORD-aligned, which a slice of uint32s is.
	buf := make([]uint32, (len(acl)+3)/4)
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), len(acl)), acl)
	next, err := windows.NewSecurityDescriptor()
	if err != nil {
		return err
	}
	if err := next.SetDACL((*windows.ACL)(unsafe.Pointer(&buf[0])), true, false); err != nil {
		return err
	}
	kept := windows.SECURITY_DESCRIPTOR_CONTROL(windows.SE_DACL_PROTECTED | windows.SE_DACL_AUTO_INHERITED)
	set := control & kept
	if autoInherit && set&windows.SE_DACL_AUTO_INHERITED != 0 {
		set |= windows.SE_DACL_AUTO_INHERIT_REQ
	}
	if err := next.SetControl(kept|windows.SE_DACL_AUTO_INHERIT_REQ, set); err != nil {
		return err
	}
	err = windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, next)
	runtime.KeepAlive(buf)
	return err
}

// sidBytes is sid, as its bytes.
func sidBytes(sid *windows.SID) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(sid)), sid.Len())
}

// Unguard takes each guard's entry for sid away from each of places, as
// surveys and checks guarded them, leaving every other entry as it was:
// the uninstall does it before it deletes the account. A file or folder
// that's gone, or another one in its place, by its volume serial number
// and file ID, it leaves. It acts as LocalSystem, with
// SeRestorePrivilege, opening each folder as it is, never following a
// reparse point at its end. Copies of the entry that files and folders
// made in a guarded folder since inherited are left: they deny an
// account that's then deleted, whose SID Windows never gives again.
func Unguard(ctx context.Context, sid *windows.SID, places []Place) error {
	return onThread(0, func(*thread) error {
		for _, p := range places {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := unguard(p, sid); err != nil {
				return err
			}
		}
		return nil
	})
}

// UnguardTree is Unguard for a drive the operator allowed for jobs (ADR
// 0027): besides each guard's own entry on each of places, it takes off
// the copies of it on what's inside a guarded folder (withoutCopies),
// which would keep the account off it although the drive is allowed.
// Below that it walks down only into folders that held such a copy: a
// folder made before its guard was put got none, so neither did
// anything made in it since. It never follows a reparse point. A file
// or folder below that's gone it leaves, and one it can't open or
// change it names, carrying on with the rest.
func UnguardTree(ctx context.Context, sid *windows.SID, places []Place) error {
	return onThread(0, func(*thread) error {
		var errs []error
		for _, p := range places {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := unguard(p, sid); err != nil {
				errs = append(errs, err)
				continue
			}
			errs = append(errs, unguardBelowPlace(ctx, p, sid))
		}
		return errors.Join(errs...)
	})
}

// unguardBelowPlace takes the copies of the guard's entry for
// sid off what's below p, if it's the folder p records.
func unguardBelowPlace(ctx context.Context, p Place, sid *windows.SID) error {
	h, err := openPath(p.Path, windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES)
	if gone(err) {
		return nil
	}
	if err != nil {
		return &os.PathError{Op: "open", Path: p.Path, Err: err}
	}
	id, err := identify(h)
	if err != nil || !id.folder() || id.volume != p.Volume || id.id != p.ID {
		windows.CloseHandle(h)
		return nil
	}
	return unguardBelow(ctx, h, p.Path, sid)
}

// unguardBelow takes the copies of the guard's entry for sid
// off each entry in the folder h is open on, at path, with
// FILE_LIST_DIRECTORY, and walks down into each folder that holds one
// first: a folder keeps its copy until all below it is done, so a walk
// cut short finds it again next time. It closes h.
func unguardBelow(ctx context.Context, h windows.Handle, path string, sid *windows.SID) error {
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return &os.PathError{Op: "list", Path: path, Err: err}
	}
	var errs []error
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := Join(path, e.Name())
		c, err := openAt(h, e.Name(), windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES, 0)
		switch {
		case gone(err):
			continue
		case err != nil:
			errs = append(errs, &os.PathError{Op: "open", Path: p, Err: err})
			continue
		}
		errs = append(errs, unguardEntry(ctx, c, p, sid))
		windows.CloseHandle(c)
	}
	return errors.Join(errs...)
}

// unguardEntry takes the copies of the guard's entry for sid
// (withoutCopies) off what c is open on, at path, with READ_CONTROL and WRITE_DAC: off
// what's below it first, if it's a folder that holds one.
func unguardEntry(ctx context.Context, c windows.Handle, path string, sid *windows.SID) error {
	id, err := identify(c)
	if gone(err) {
		return nil
	}
	if err != nil {
		return &os.PathError{Op: "read", Path: path, Err: err}
	}
	// A copy's form follows whether it's a directory, a junction among
	// them; the walk goes into a folder alone, never through a reparse
	// point.
	folder := id.attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	has := false
	err = editDACL(c, func(acl []byte) ([]byte, bool, error) {
		_, unmarked, _ := withoutCopies(acl, sidBytes(sid), false, folder)
		_, marked, _ := withoutCopies(acl, sidBytes(sid), true, folder)
		has = unmarked || marked
		return acl, false, nil
	})
	switch {
	case errors.Is(err, errNoDACL) || gone(err):
		return nil
	case err != nil:
		return &os.PathError{Op: "read the DACL of", Path: path, Err: err}
	case !has:
		return nil
	}
	if id.folder() {
		l, err := reopen(c, windows.FILE_LIST_DIRECTORY, windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT)
		if gone(err) {
			return nil
		}
		if err != nil {
			return &os.PathError{Op: "open", Path: path, Err: err}
		}
		// Its copy stays until all below it is done, so a walk cut short
		// comes back for what's below.
		if err := unguardBelow(ctx, l, path, sid); err != nil {
			return err
		}
	}
	// An unmarked copy is an explicit entry, which editDACL takes off
	// keeping the DACL inherited automatically, if it is; only an
	// inherited one needs editInherited, which can't (#512).
	inherited := false
	err = editDACL(c, func(acl []byte) ([]byte, bool, error) {
		out, changed, err := withoutCopies(acl, sidBytes(sid), false, folder)
		if err == nil {
			_, inherited, _ = withoutCopies(out, sidBytes(sid), true, folder)
		}
		return out, changed, err
	})
	if err == nil && inherited {
		err = editInherited(c, func(acl []byte) ([]byte, bool, error) { return withoutCopies(acl, sidBytes(sid), true, folder) })
	}
	if err != nil && !errors.Is(err, errNoDACL) && !gone(err) {
		return &os.PathError{Op: "take Silkpool's denial away from", Path: path, Err: err}
	}
	return nil
}

func unguard(p Place, sid *windows.SID) error {
	h, err := openPath(p.Path, windows.READ_CONTROL|windows.WRITE_DAC)
	if gone(err) {
		return nil
	}
	if err != nil {
		return &os.PathError{Op: "open", Path: p.Path, Err: err}
	}
	defer windows.CloseHandle(h)
	id, err := identify(h)
	if err != nil {
		return &os.PathError{Op: "read", Path: p.Path, Err: err}
	}
	if id.reparse() || id.volume != p.Volume || id.id != p.ID {
		return nil
	}
	err = editDACL(h, func(acl []byte) ([]byte, bool, error) { return withoutGuard(acl, sidBytes(sid)) })
	if err != nil && !errors.Is(err, errNoDACL) {
		return &os.PathError{Op: "take Silkpool's denial away from", Path: p.Path, Err: err}
	}
	return nil
}
