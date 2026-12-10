package slot

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// hookProgram is the silkpool.exe the hook runs: the slot hosts' copy
// for the agent's version, which the service account may run.
func (l Layout) hookProgram() string { return l.Program }

// writeShared writes data to path in a slot's folder, which the account
// may pass through but change nothing in: the agent's file, which the
// service account may read and nothing more, protected from what's
// above it (replaceFile).
func (s *Slots) writeShared(path string, data []byte) error {
	sid, err := s.serviceSID()
	if err != nil {
		return err
	}
	agent, err := agentSID()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("O:%[1]sD:P(A;;FA;;;%[1]s)(A;;FR;;;%[2]s)", agent, sid))
	if err != nil {
		return err
	}
	return replaceFile(path, data, sd)
}

// renamed is called once replaceFile has renamed the new file into
// place, before it closes its handle. Only tests set it.
var renamed = func(path string) {}

// fileRenameInfo is FILE_RENAME_INFO as FileRenameInfoEx takes it, with
// its flags, and the name's first character.
type fileRenameInfo struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// replaceFile writes data to a new file beside path, with sd from the
// start, and renames it over path with POSIX semantics, so a job's hook
// reads the old file or the new one, never part of one, and a hook still
// holding the old file open, sharing it for deletion as it does, never
// keeps the new one from taking its name: the next reader gets it.
func replaceFile(path string, data []byte, sd *windows.SECURITY_DESCRIPTOR) error {
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	p, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	// Shared for reading, so a hook that opens the list once it's renamed,
	// before this handle closes, reads it.
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ, attributesOf(sd), windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &os.PathError{Op: "create", Path: tmp, Err: err}
	}
	f := os.NewFile(uintptr(h), tmp)
	_, err = f.Write(data)
	if err == nil {
		err = rename(windows.Handle(f.Fd()), path)
	}
	if err == nil {
		renamed(path)
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// rename renames the file h is open on to path, replacing what's there
// with POSIX semantics: the name moves even while another handle, which
// shared deletion, holds the file it replaces.
func rename(h windows.Handle, path string) error {
	name, err := windows.UTF16FromString(path)
	if err != nil {
		return err
	}
	size := len(name)*2 - 2
	buf := make([]byte, int(unsafe.Offsetof(fileRenameInfo{}.FileName))+size+2)
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.FileNameLength = uint32(size)
	copy(unsafe.Slice(&info.FileName[0], len(name)), name)
	if err := windows.SetFileInformationByHandle(h, windows.FileRenameInfoEx, &buf[0], uint32(len(buf))); err != nil {
		return &os.LinkError{Op: "rename", Old: "", New: path, Err: err}
	}
	return nil
}
