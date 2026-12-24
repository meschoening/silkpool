package slot

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/meschoening/silkpool/internal/winexposure"
	"github.com/meschoening/silkpool/internal/winslot"
)

// What the clean does about the service account's registry hives when
// something outside Silkpool keeps them loaded (#519): it unloads them
// as reg unload does, and reads what holds them. It never forces an
// unload, closes another process's handle or ends a process.

// HiveUse is what a look for the holders of an account's hives,
// HKEY_USERS\<sid> and HKEY_USERS\<sid>_Classes, found.
type HiveUse struct {
	// Logons are the account's logon sessions, each by its ID and type.
	Logons []string
	// Holders are the processes with a key open in the hives, by process
	// ID.
	Holders []HiveHolder
	// Unread is how many processes with registry keys open couldn't be
	// looked into, any of which may hold the hives too. The System process
	// is always one.
	Unread int
}

// HiveHolder is a process with a key open in an account's hives.
type HiveHolder struct {
	PID uint32
	// Program is its program's path, or "" if it couldn't be read, and
	// Services the services it hosts.
	Program  string
	Services []string
	// Key is one of the Keys keys it has open there, as the kernel names
	// it, \REGISTRY\USER\<sid>\....
	Key  string
	Keys int
}

// name is the holder's program as an operator is told it: its file name,
// never its path, which can hold a user's name and would reach the Hub.
// It's "" if the program couldn't be read.
func (h HiveHolder) name() string {
	if h.Program == "" {
		return ""
	}
	return filepath.Base(h.Program)
}

// unloadProfile tries once to unload sid's hives, still loaded after
// profileWait. If Windows refuses, it fails, naming the programs that
// hold them, as the slot's failure shows it, and logs the rest. A lookup
// that fails only leaves unnamed what it couldn't read.
func (s *Slots) unloadProfile(sid string) error {
	log := s.logger()
	classes, err := s.machine.UnloadProfile(sid)
	if err == nil {
		log.Info("unloaded the service account's registry hive, which was still loaded after nothing of the account ran",
			"waited", s.profileWait, "classesLoaded", classes)
		return nil
	}
	use, lookup := s.machine.HiveUse(sid)
	log.Warn("Windows refused to unload the service account's registry hive", "err", err, "classesLoaded", classes,
		"logonSessions", use.Logons, "holders", len(use.Holders), "unreadProcesses", use.Unread)
	if lookup != nil {
		log.Warn("couldn't read everything about what holds the service account's registry hive", "err", lookup)
	}
	var names []string
	for _, h := range use.Holders {
		log.Warn("a process holds the service account's registry hive", "pid", h.PID, "program", h.name(),
			"services", h.Services, "keys", h.Keys, "key", h.Key)
		name := h.name()
		if name == "" {
			continue
		}
		if len(h.Services) > 0 {
			name += " (" + strings.Join(h.Services, ", ") + ")"
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	switch len(names) {
	case 0:
		return errors.New("something is holding the service account's registry hive, and Silkpool couldn't tell which program. Restart this machine")
	case 1:
		return fmt.Errorf("another program is holding the service account's registry hive: %s. Close it, or restart this machine", names[0])
	}
	return fmt.Errorf("other programs are holding the service account's registry hive: %s. Close them, or restart this machine", strings.Join(names, ", "))
}

var (
	procRegUnLoadKey = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegUnLoadKeyW")
	procNtQueryKey   = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryKey")

	secur32                       = windows.NewLazySystemDLL("secur32.dll")
	procLsaEnumerateLogonSessions = secur32.NewProc("LsaEnumerateLogonSessions")
	procLsaGetLogonSessionData    = secur32.NewProc("LsaGetLogonSessionData")
	procLsaFreeReturnBuffer       = secur32.NewProc("LsaFreeReturnBuffer")
)

// hiveLoaded reports whether the hive HKEY_USERS\<name> is loaded.
func hiveLoaded(name string) (bool, error) {
	k, err := registry.OpenKey(registry.USERS, name, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	k.Close()
	return true, nil
}

// UnloadProfile unloads HKEY_USERS\<sid>_Classes, if it's loaded, and
// then HKEY_USERS\<sid>, each with one RegUnLoadKey, which Windows
// refuses while a key in the hive is open. It stops at the first it's
// refused, so the account's own hive, which the clean looks for, stays
// loaded while its _Classes does.
func (local) UnloadProfile(sid string) (classes bool, err error) {
	if classes, err = hiveLoaded(sid + "_Classes"); err != nil {
		return false, err
	}
	if classes {
		if err := unloadHive(sid + "_Classes"); err != nil {
			return true, err
		}
	}
	return classes, unloadHive(sid)
}

// unloadHive unloads HKEY_USERS\<name>. One that isn't loaded, or no
// longer is, is unloaded.
func unloadHive(name string) error {
	if loaded, err := hiveLoaded(name); err != nil || !loaded {
		return err
	}
	key, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	err = winexposure.WithBackupPrivileges(func() error {
		if r, _, _ := procRegUnLoadKey.Call(uintptr(registry.USERS), uintptr(unsafe.Pointer(key))); r != 0 {
			return windows.Errno(r)
		}
		return nil
	})
	if err == nil {
		return nil
	}
	if loaded, lerr := hiveLoaded(name); lerr == nil && !loaded {
		return nil
	}
	return fmt.Errorf(`unloading HKEY_USERS\%s: %w`, name, err)
}

// HiveUse looks for what holds sid's hives. It only reads. What it could
// read comes with an error naming what it couldn't.
func (local) HiveUse(sid string) (HiveUse, error) {
	var use HiveUse
	var failed []error
	var err error
	if use.Logons, err = logonSessions(sid); err != nil {
		failed = append(failed, fmt.Errorf("the account's logon sessions: %w", err))
	}
	if use.Holders, use.Unread, err = keyHolders(sid); err != nil {
		failed = append(failed, fmt.Errorf("the processes with its keys open: %w", err))
	}
	if len(use.Holders) > 0 {
		services, err := servicesByProcess()
		if err != nil {
			failed = append(failed, fmt.Errorf("the services those processes host: %w", err))
		}
		for i := range use.Holders {
			h := &use.Holders[i]
			h.Services = services[h.PID]
			if h.Program, err = winslot.ProgramOf(h.PID); err != nil {
				failed = append(failed, fmt.Errorf("process %d's program: %w", h.PID, err))
			}
		}
	}
	return use, errors.Join(failed...)
}

// logonSessionData is the start of SECURITY_LOGON_SESSION_DATA, up to
// its Sid.
type logonSessionData struct {
	Size                                         uint32
	LogonID                                      windows.LUID
	UserName, LogonDomain, AuthenticationPackage windows.NTUnicodeString
	LogonType, Session                           uint32
	Sid                                          *windows.SID
}

// logonTypes names SECURITY_LOGON_TYPE's values.
var logonTypes = map[uint32]string{2: "Interactive", 3: "Network", 4: "Batch", 5: "Service", 7: "Unlock",
	8: "NetworkCleartext", 9: "NewCredentials", 10: "RemoteInteractive", 11: "CachedInteractive"}

// logonSessions returns the logon sessions whose user is sid. Those it
// can't read, any of which may be sid's, fail it, but one that has ended.
func logonSessions(sid string) ([]string, error) {
	want, err := windows.StringToSid(sid)
	if err != nil {
		return nil, err
	}
	var n uint32
	var luids *windows.LUID
	if r, _, _ := procLsaEnumerateLogonSessions.Call(uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&luids))); r != 0 {
		return nil, fmt.Errorf("listing them: %w", windows.NTStatus(r))
	}
	defer procLsaFreeReturnBuffer.Call(uintptr(unsafe.Pointer(luids)))
	var found []string
	unread := 0
	for _, l := range unsafe.Slice(luids, n) {
		var d *logonSessionData
		r, _, _ := procLsaGetLogonSessionData.Call(uintptr(unsafe.Pointer(&l)), uintptr(unsafe.Pointer(&d)))
		if r != 0 || d == nil {
			if windows.NTStatus(r) != windows.STATUS_NO_SUCH_LOGON_SESSION {
				unread++
			}
			continue
		}
		if d.Sid != nil && d.Sid.Equals(want) {
			kind := logonTypes[d.LogonType]
			if kind == "" {
				kind = fmt.Sprintf("type %d", d.LogonType)
			}
			found = append(found, fmt.Sprintf("%#x:%#x, %s", l.HighPart, l.LowPart, kind))
		}
		procLsaFreeReturnBuffer.Call(uintptr(unsafe.Pointer(d)))
	}
	if unread > 0 {
		return found, fmt.Errorf("%d of the machine's %d couldn't be read", unread, n)
	}
	return found, nil
}

// handleEntry is SYSTEM_HANDLE_TABLE_ENTRY_INFO_EX.
type handleEntry struct {
	Object                uintptr
	UniqueProcessID       uintptr
	HandleValue           uintptr
	GrantedAccess         uint32
	CreatorBackTraceIndex uint16
	ObjectTypeIndex       uint16
	HandleAttributes      uint32
	Reserved              uint32
}

// keyHolders returns the processes with a key open in sid's hives, by
// process ID, without their programs and services, and how many processes
// with keys open it couldn't look into. It copies each key handle on the
// machine to read its key's name, and closes the copy.
func keyHolders(sid string) (holders []HiveHolder, unread int, err error) {
	// A key of this process's own tells which type index keys have.
	own, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE`, registry.QUERY_VALUE)
	if err != nil {
		return nil, 0, err
	}
	defer own.Close()
	entries, err := handles()
	if err != nil {
		return nil, 0, fmt.Errorf("listing the machine's handles: %w", err)
	}
	self := uintptr(windows.GetCurrentProcessId())
	i := slices.IndexFunc(entries, func(e handleEntry) bool {
		return e.UniqueProcessID == self && e.HandleValue == uintptr(own)
	})
	if i < 0 {
		return nil, 0, fmt.Errorf("its own key isn't among the machine's %d handles", len(entries))
	}
	keyType := entries[i].ObjectTypeIndex

	held := map[uint32]*HiveHolder{}
	missed := map[uint32]bool{}
	procs := map[uint32]windows.Handle{}
	defer func() {
		for _, p := range procs {
			if p != 0 {
				windows.CloseHandle(p)
			}
		}
	}()
	// A key's name is at most 64 KiB, after its length.
	buf := make([]uint16, 1<<15+2)
	for _, e := range entries {
		if e.ObjectTypeIndex != keyType {
			continue
		}
		pid := uint32(e.UniqueProcessID)
		p, ok := procs[pid]
		if !ok {
			// ERROR_INVALID_PARAMETER is a process that has ended.
			p, err = windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, pid)
			if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				missed[pid] = true
			}
			procs[pid] = p
		}
		if p == 0 {
			continue
		}
		var h windows.Handle
		if err := windows.DuplicateHandle(p, windows.Handle(e.HandleValue), windows.CurrentProcess(), &h, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
			// ERROR_INVALID_HANDLE is one closed since.
			if !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
				missed[pid] = true
			}
			continue
		}
		key, err := keyName(h, buf)
		if errors.Is(err, windows.STATUS_OBJECT_TYPE_MISMATCH) {
			// The key was closed since, and its handle's number is another
			// object's now.
			windows.CloseHandle(h)
			continue
		}
		windows.RegCloseKey(h)
		switch {
		case err != nil:
			missed[pid] = true
		case inHive(key, sid) && held[pid] == nil:
			held[pid] = &HiveHolder{PID: pid, Key: key, Keys: 1}
		case inHive(key, sid):
			held[pid].Keys++
		}
	}
	for _, h := range held {
		holders = append(holders, *h)
	}
	slices.SortFunc(holders, func(a, b HiveHolder) int { return int(a.PID) - int(b.PID) })
	return holders, len(missed), nil
}

// inHive reports whether the key the kernel names name is in sid's
// hives.
func inHive(name, sid string) bool {
	rest, ok := strings.CutPrefix(strings.ToUpper(name), strings.ToUpper(`\REGISTRY\USER\`+sid))
	if !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, "_CLASSES")
	return rest == "" || rest[0] == '\\'
}

// handles lists every handle on the machine
// (SystemExtendedHandleInformation).
func handles() ([]handleEntry, error) {
	size := uint32(1 << 22)
	for {
		buf := make([]byte, size)
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemExtendedHandleInformation, unsafe.Pointer(&buf[0]), size, &need)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			size = max(size*2, need+1<<16)
			continue
		}
		if err != nil {
			return nil, err
		}
		n := *(*uintptr)(unsafe.Pointer(&buf[0]))
		first := (*handleEntry)(unsafe.Pointer(&buf[2*unsafe.Sizeof(uintptr(0))]))
		return slices.Clone(unsafe.Slice(first, n)), nil
	}
}

// keyName reads the kernel's name of the registry key h into buf, and
// returns it. It fails with STATUS_OBJECT_TYPE_MISMATCH for anything but
// a key, where NtQueryObject, which names any object, can wait forever
// on a pipe.
func keyName(h windows.Handle, buf []uint16) (string, error) {
	const keyNameInformation = 3
	var n uint32
	r, _, _ := procNtQueryKey.Call(uintptr(h), keyNameInformation, uintptr(unsafe.Pointer(&buf[0])), uintptr(2*len(buf)), uintptr(unsafe.Pointer(&n)))
	if r != 0 {
		return "", windows.NTStatus(r)
	}
	// KEY_NAME_INFORMATION is the name's length in bytes, a ULONG, and
	// then the name, with no NUL after it.
	size := uint32(buf[0]) | uint32(buf[1])<<16
	return windows.UTF16ToString(buf[2 : 2+size/2]), nil
}

// servicesByProcess returns the names of the services each process that
// hosts any runs.
func servicesByProcess() (map[uint32][]string, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT|windows.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(scm)
	size := uint32(1 << 16)
	for {
		buf := make([]byte, size)
		var need, n uint32
		err := windows.EnumServicesStatusEx(scm, windows.SC_ENUM_PROCESS_INFO, windows.SERVICE_WIN32, windows.SERVICE_ACTIVE, &buf[0], size, &need, &n, nil, nil)
		if errors.Is(err, windows.ERROR_MORE_DATA) && need > 0 {
			// need is what's left past size.
			size += need
			continue
		}
		if err != nil {
			return nil, err
		}
		services := map[uint32][]string{}
		if n > 0 {
			for _, s := range unsafe.Slice((*windows.ENUM_SERVICE_STATUS_PROCESS)(unsafe.Pointer(&buf[0])), n) {
				pid := s.ServiceStatusProcess.ProcessId
				services[pid] = append(services[pid], windows.UTF16PtrToString(s.ServiceName))
			}
		}
		return services, nil
	}
}
