package winexposure

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Volumes returns every local volume but the system drive's, whose root
// is system, such as C:\: fixed, removable and optical, with a drive
// letter or without, each with what Windows reports of it, and no Top
// yet. Letters come first, in order, then the volumes without one. A
// volume that isn't ready, such as an empty disc drive or one BitLocker
// keeps locked, or that holds no file system Windows knows, has nothing
// anyone can read, so it's left out; so is a network drive, which isn't
// the machine's own (ADR 0027). One whose mount points or file system
// can't be read is listed Unlisted, so the check looks at its root
// alone: no other volume's failure fails the check.
func Volumes(system string) ([]Drive, error) {
	sys, err := volumeName(system)
	if err != nil {
		return nil, fmt.Errorf("reading the system drive's volume: %w", err)
	}
	buf := make([]uint16, windows.MAX_PATH+1)
	find, err := windows.FindFirstVolume(&buf[0], uint32(len(buf)))
	if err != nil {
		return nil, err
	}
	defer windows.FindVolumeClose(find)
	var drives []Drive
	for {
		name := windows.UTF16ToString(buf)
		if d, ok := volume(name, sys); ok {
			drives = append(drives, d)
		}
		if err := windows.FindNextVolume(find, &buf[0], uint32(len(buf))); errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			break
		} else if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(drives, func(a, b Drive) int {
		switch {
		case a.Letter != "" && b.Letter == "":
			return -1
		case a.Letter == "" && b.Letter != "":
			return 1
		}
		return strings.Compare(strings.ToLower(a.Root), strings.ToLower(b.Root))
	})
	return drives, nil
}

// volume reads the volume whose volume path is name, such as
// \\?\Volume{...}\, and reports false for one Volumes leaves out: the
// system drive's, whose volume path is system, among them.
func volume(name, system string) (Drive, bool) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil || strings.EqualFold(name, system) {
		return Drive{}, false
	}
	switch windows.GetDriveType(p) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
	default:
		return Drive{}, false
	}
	d := Drive{Root: name, Volume: name}
	paths, err := mountPaths(p)
	for _, m := range paths {
		if len(m) == 3 && m[1] == ':' && m[2] == '\\' {
			d.Letter, d.Root = strings.ToUpper(m[:2]), strings.ToUpper(m)
			break
		}
	}
	if d.Letter == "" && len(paths) > 0 {
		d.Mount = paths[0]
	}
	label := make([]uint16, windows.MAX_PATH+1)
	fs := make([]uint16, windows.MAX_PATH+1)
	var flags, serial uint32
	if err == nil {
		err = windows.GetVolumeInformation(p, &label[0], uint32(len(label)), &serial, nil, &flags, &fs[0], uint32(len(fs)))
	}
	if isAny(err, windows.ERROR_NOT_READY, windows.ERROR_UNRECOGNIZED_VOLUME, windows.ERROR_DEV_NOT_EXIST) {
		return d, false
	}
	// Windows' own partitions are told by their partition, whatever their
	// file system says.
	d.OS = d.Letter == "" && windowsOwn(name)
	if err != nil {
		d.Unlisted = true
		return d, true
	}
	d.Label, d.FileSystem = windows.UTF16ToString(label), windows.UTF16ToString(fs)
	d.ID = VolumeID(name, serial)
	d.NoPermissions = flags&windows.FILE_PERSISTENT_ACLS == 0
	d.ReadOnly = flags&windows.FILE_READ_ONLY_VOLUME != 0
	return d, true
}

// volumeName returns the volume path of the volume mounted at root,
// such as C:\.
func volumeName(root string) (string, error) {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeNameForVolumeMountPoint(p, &buf[0], uint32(len(buf))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

// mountPaths returns the letters and folders the volume p is mounted
// at, such as D:\ and C:\mnt\data\.
func mountPaths(p *uint16) ([]string, error) {
	buf := make([]uint16, windows.MAX_PATH+1)
	var n uint32
	for {
		err := windows.GetVolumePathNamesForVolumeName(p, &buf[0], uint32(len(buf)), &n)
		if errors.Is(err, windows.ERROR_MORE_DATA) {
			buf = make([]uint16, n)
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	var paths []string
	for rest := buf[:n]; len(rest) > 0 && rest[0] != 0; {
		end := slices.Index(rest, 0)
		if end < 0 {
			end = len(rest)
		}
		paths = append(paths, windows.UTF16ToString(rest[:end]))
		rest = rest[min(end+1, len(rest)):]
	}
	return paths, nil
}

// ioctlDiskGetPartitionInfoEx is IOCTL_DISK_GET_PARTITION_INFO_EX,
// which any handle may ask.
const ioctlDiskGetPartitionInfoEx = 0x70048

// partitionInfoEx is PARTITION_INFORMATION_EX, with its union as bytes:
// an MBR partition's type is its first byte, and a GPT partition's its
// first 16, a GUID.
type partitionInfoEx struct {
	Style            uint32
	_                uint32
	StartingOffset   int64
	Length           int64
	Number           uint32
	Rewrite          byte
	ServicePartition byte
	_                [2]byte
	Union            [112]byte
}

// The partition styles.
const (
	partitionStyleMBR = 0
	partitionStyleGPT = 1
)

// Windows' own GPT partition types, and MBR's: the EFI system
// partition, the Microsoft reserved partition and the recovery
// partition.
var (
	ownGPT = []windows.GUID{
		{Data1: 0xc12a7328, Data2: 0xf81f, Data3: 0x11d2, Data4: [8]byte{0xba, 0x4b, 0x00, 0xa0, 0xc9, 0x3e, 0xc9, 0x3b}},
		{Data1: 0xe3c9e316, Data2: 0x0b5c, Data3: 0x4db8, Data4: [8]byte{0x81, 0x7d, 0xf9, 0x2d, 0xf0, 0x02, 0x15, 0xae}},
		{Data1: 0xde94bba4, Data2: 0x06d1, Data3: 0x4d40, Data4: [8]byte{0xa1, 0x6a, 0xbf, 0xd5, 0x01, 0x79, 0xd6, 0xac}},
	}
	ownMBR = []byte{0xef, 0x27}
)

// windowsOwn reports whether the volume whose volume path is name is on
// one of Windows' own partitions, by its partition's type, or one
// Windows marks a service partition, as it does the recovery partition.
// A volume whose partition can't be read, such as a disc's, isn't.
func windowsOwn(name string) bool {
	device := `\\.\` + strings.TrimSuffix(strings.TrimPrefix(name, `\\?\`), `\`)
	p, err := windows.UTF16PtrFromString(device)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var info partitionInfoEx
	var n uint32
	if err := windows.DeviceIoControl(h, ioctlDiskGetPartitionInfoEx, nil, 0, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &n, nil); err != nil {
		return false
	}
	if info.ServicePartition != 0 {
		return true
	}
	switch info.Style {
	case partitionStyleGPT:
		t := *(*windows.GUID)(unsafe.Pointer(&info.Union[0]))
		return slices.Contains(ownGPT, t)
	case partitionStyleMBR:
		return slices.Contains(ownMBR, info.Union[0])
	}
	return false
}

// volumeNameGUID is GetFinalPathNameByHandle's VOLUME_NAME_GUID.
const volumeNameGUID = 0x1

// volumePathOf returns the path of what h is open on by its volume path,
// such as \\?\Volume{...}\photos, which names it whatever letter its
// drive has.
func volumePathOf(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameGUID)
	if err != nil {
		return "", err
	}
	if int(n) >= len(buf) {
		return "", windows.ERROR_INSUFFICIENT_BUFFER
	}
	return windows.UTF16ToString(buf[:n]), nil
}
