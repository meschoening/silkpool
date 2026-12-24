package exposure

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// getattrlist(2), fgetattrlist(2) and fsetattrlist(2), which x/sys has no
// function for, called in libSystem as x/sys calls its own, without cgo:
// macOS keeps no promise for a system call made any other way.

//go:cgo_import_dynamic libc_getattrlist getattrlist "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_fgetattrlist fgetattrlist "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_fsetattrlist fsetattrlist "/usr/lib/libSystem.B.dylib"

var libc_getattrlist_trampoline_addr, libc_fgetattrlist_trampoline_addr, libc_fsetattrlist_trampoline_addr uintptr

//go:linkname syscall_syscall6 syscall.syscall6
func syscall_syscall6(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err syscall.Errno)

// attributes reads what list asks of path, never through a link at its
// end.
func attributes(path string, list unix.Attrlist) ([]byte, error) {
	list.Bitmapcount = unix.ATTR_BIT_MAP_COUNT
	p, err := unix.BytePtrFromString(path)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, maxAttributes)
	_, _, errno := syscall_syscall6(libc_getattrlist_trampoline_addr, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&list)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), unix.FSOPT_NOFOLLOW, 0)
	return packed(buf, errno)
}

// fileAttributes reads what list asks of f.
func fileAttributes(f *os.File, list unix.Attrlist) ([]byte, error) {
	list.Bitmapcount = unix.ATTR_BIT_MAP_COUNT
	buf := make([]byte, maxAttributes)
	_, _, errno := syscall_syscall6(libc_fgetattrlist_trampoline_addr, f.Fd(), uintptr(unsafe.Pointer(&list)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	return packed(buf, errno)
}

// setFileAttributes sets what list names of f to b.
func setFileAttributes(f *os.File, list unix.Attrlist, b []byte) error {
	list.Bitmapcount = unix.ATTR_BIT_MAP_COUNT
	_, _, errno := syscall_syscall6(libc_fsetattrlist_trampoline_addr, f.Fd(), uintptr(unsafe.Pointer(&list)),
		uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// maxAttributes is room for the attributes asked for: an ACL of 128
// entries, the most macOS keeps, is 3 KB.
const maxAttributes = 8192

// packed is the attributes getattrlist or fgetattrlist put in buf, after
// their length, or errno.
func packed(buf []byte, errno syscall.Errno) ([]byte, error) {
	if errno != 0 {
		return nil, errno
	}
	n := int(binary.NativeEndian.Uint32(buf))
	if n < 4 || n > len(buf) {
		return nil, fmt.Errorf("it gave %d bytes of attributes", n)
	}
	return buf[4:n], nil
}

// referred is the data that the attrreference at the start of b refers
// to, from where the reference is, or nil.
func referred(b []byte) []byte {
	if len(b) < 8 {
		return nil
	}
	at, n := int(int32(binary.NativeEndian.Uint32(b))), int(binary.NativeEndian.Uint32(b[4:]))
	if at < 0 || at+n > len(b) {
		return nil
	}
	return b[at : at+n]
}
