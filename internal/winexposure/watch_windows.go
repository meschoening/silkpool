package winexposure

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The volume watch tells the agent when a volume arrives, leaves or
// changes, so it looks at the machine's drives then, not at the next
// slot's preparation (ADR 0027, #513). It asks the configuration manager
// (cfgmgr32's CM_Register_Notification) twice over:
//
//   - for the volume device interface, GUID_DEVINTERFACE_VOLUME, which
//     arrives and leaves with each volume, a stick plugged in or pulled
//     out among them; and
//   - for each volume, by a handle to it, for the volume's own events:
//     its file system mounted or dismounted, as a format does; a letter
//     or mount point it gets or loses; and media put in or taken out,
//     as a disc or a card.
//
// The handle is opened with no access, which goes to the volume's
// device, not its file system: it doesn't mount the file system, and a
// format's or chkdsk's lock of the volume doesn't count it. It's closed
// as soon as the registration is made, which lasts without it, so the
// watch never holds an eject up.

// The configuration manager's notifications, which x/sys doesn't have.
var (
	cfgmgr32                     = windows.NewLazySystemDLL("cfgmgr32.dll")
	procCMRegisterNotification   = cfgmgr32.NewProc("CM_Register_Notification")
	procCMUnregisterNotification = cfgmgr32.NewProc("CM_Unregister_Notification")
)

// CM_NOTIFY_FILTER_TYPE's values.
const (
	cmNotifyFilterTypeDeviceInterface = 0
	cmNotifyFilterTypeDeviceHandle    = 1
)

// CM_NOTIFY_ACTION's values.
const (
	cmNotifyActionDeviceInterfaceArrival  = 0
	cmNotifyActionDeviceInterfaceRemoval  = 1
	cmNotifyActionDeviceQueryRemove       = 2
	cmNotifyActionDeviceQueryRemoveFailed = 3
	cmNotifyActionDeviceRemovePending     = 4
	cmNotifyActionDeviceRemoveComplete    = 5
	cmNotifyActionDeviceCustomEvent       = 6
)

// cmNotifyFilter is CM_NOTIFY_FILTER: four DWORDs, then a union whose
// largest member is a device instance ID of MAX_DEVICE_ID_LEN, 200,
// WCHARs, and which holds a class's GUID or a handle at its start. Its
// union is in uint64s, so a handle in it is aligned as in C: 416 bytes
// in all.
type cmNotifyFilter struct {
	size, flags, filterType, reserved uint32
	u                                 [50]uint64
}

// cmNotifyEventData is the start of CM_NOTIFY_EVENT_DATA: its filter's
// type, then, for a device interface, the interface class's GUID and its
// symbolic link, a string that starts at link; and for a handle's custom
// event, the event's GUID, followed by data the watch doesn't read.
type cmNotifyEventData struct {
	filterType, reserved uint32
	guid                 windows.GUID
	link                 [1]uint16
}

// guidDevinterfaceVolume is GUID_DEVINTERFACE_VOLUME, the volume device
// interface's class.
var guidDevinterfaceVolume = windows.GUID{Data1: 0x53f5630d, Data2: 0xb6bf, Data3: 0x11d0, Data4: [8]byte{0x94, 0xf2, 0x00, 0xa0, 0xc9, 0x1e, 0xfb, 0x8b}}

// volumeEvents are the custom events of a volume, from ioevent.h, after
// which the watch says it changed: what it holds or how it's reached may
// be otherwise. A lock alone changes nothing, and its unlock, as a
// format's ends, comes after.
var volumeEvents = []windows.GUID{
	// GUID_IO_VOLUME_MOUNT and GUID_IO_VOLUME_DISMOUNT: a file system
	// mounted on it, as after a format, or taken off it.
	{Data1: 0xb5804878, Data2: 0x1a96, Data3: 0x11d2, Data4: [8]byte{0x8f, 0xfd, 0x00, 0xa0, 0xc9, 0xa0, 0x6d, 0x32}},
	{Data1: 0xd16a55e8, Data2: 0x1059, Data3: 0x11d2, Data4: [8]byte{0x8f, 0xfd, 0x00, 0xa0, 0xc9, 0xa0, 0x6d, 0x32}},
	// GUID_IO_VOLUME_UNLOCK: a lock, as a format's, has ended.
	{Data1: 0x9a8c3d68, Data2: 0xd0cb, Data3: 0x11d1, Data4: [8]byte{0x8f, 0xef, 0x00, 0xa0, 0xc9, 0xa0, 0x6d, 0x32}},
	// GUID_IO_VOLUME_CHANGE: its file system says it changed, as its
	// label.
	{Data1: 0x7373654a, Data2: 0x812a, Data3: 0x11d0, Data4: [8]byte{0xbe, 0xc7, 0x08, 0x00, 0x2b, 0xe2, 0x09, 0x2f}},
	// GUID_IO_VOLUME_NAME_CHANGE: it got or lost a letter or a mount
	// point.
	{Data1: 0x2de97f83, Data2: 0x4c06, Data3: 0x11d2, Data4: [8]byte{0xa5, 0x32, 0x00, 0x60, 0x97, 0x13, 0x05, 0x5a}},
	// GUID_IO_MEDIA_ARRIVAL and GUID_IO_MEDIA_REMOVAL: a disc or a card
	// put in or taken out.
	{Data1: 0xd07433c0, Data2: 0xa98e, Data3: 0x11d2, Data4: [8]byte{0x91, 0x7a, 0x00, 0xa0, 0xc9, 0x06, 0x8f, 0xf3}},
	{Data1: 0xd07433c1, Data2: 0xa98e, Data3: 0x11d2, Data4: [8]byte{0x91, 0x7a, 0x00, 0xa0, 0xc9, 0x06, 0x8f, 0xf3}},
}

// notifyCallback is the one callback every registration of the
// process's watches shares: windows.NewCallback's callbacks are never
// freed, so it's made once. Each registration's context is an ID that
// notifyTargets maps to what handles it.
var notifyCallback = sync.OnceValue(func() uintptr { return windows.NewCallback(notified) })

// notifyTargets maps each registration's ID to what handles its
// notifications.
var notifyTargets struct {
	mu   sync.Mutex
	next uintptr
	m    map[uintptr]func(action uint32, data *cmNotifyEventData)
}

// target records handle under a new ID, and returns it.
func target(handle func(action uint32, data *cmNotifyEventData)) uintptr {
	notifyTargets.mu.Lock()
	defer notifyTargets.mu.Unlock()
	if notifyTargets.m == nil {
		notifyTargets.m = map[uintptr]func(uint32, *cmNotifyEventData){}
	}
	notifyTargets.next++
	notifyTargets.m[notifyTargets.next] = handle
	return notifyTargets.next
}

// forget forgets the target id, whose registration has ended.
func forget(id uintptr) {
	notifyTargets.mu.Lock()
	defer notifyTargets.mu.Unlock()
	delete(notifyTargets.m, id)
}

// notified is PCM_NOTIFY_CALLBACK, on a thread of the system's pool. It
// returns ERROR_SUCCESS, which also lets a removal go ahead.
func notified(_ uintptr, id uintptr, action uint32, data *cmNotifyEventData, _ uint32) uintptr {
	notifyTargets.mu.Lock()
	handle := notifyTargets.m[id]
	notifyTargets.mu.Unlock()
	if handle != nil && data != nil {
		handle(action, data)
	}
	return 0
}

// register registers for the notifications f filters, which handle
// handles, and returns the registration and its target's ID.
func register(f *cmNotifyFilter, handle func(action uint32, data *cmNotifyEventData)) (uintptr, uintptr, error) {
	id := target(handle)
	var reg uintptr
	f.size = uint32(unsafe.Sizeof(*f))
	if r, _, _ := procCMRegisterNotification.Call(uintptr(unsafe.Pointer(f)), id, notifyCallback(), uintptr(unsafe.Pointer(&reg))); r != 0 {
		forget(id)
		return 0, 0, fmt.Errorf("CM_Register_Notification: CONFIGRET %#x", r)
	}
	return reg, id, nil
}

// unregister ends the registration reg, whose target is id. Windows
// waits for its callbacks that are running to return, so it's never
// called from one.
func unregister(reg, id uintptr) {
	procCMUnregisterNotification.Call(reg)
	forget(id)
}

// A VolumeWatch watches the machine's volumes (WatchVolumes).
type VolumeWatch struct {
	changed func()
	failed  func(error)
	// reg is the registration for the volume interface, and id its
	// target's.
	reg, id uintptr
	// mu holds vols, queue and stopped. vols holds each volume watched,
	// by its interface's symbolic link, in lower case, which only the
	// watch's worker (work) changes until it's stopped. queue holds the
	// registrations and their ends the callbacks hand on, in the order
	// they came, since a callback mustn't end its own registration, and
	// an arrival and a removal of the same volume mustn't cross.
	mu      sync.Mutex
	vols    map[string]*watchedVolume
	queue   []func()
	stopped bool
	// wake tells the worker the queue holds more, quit that the watch
	// has stopped, and done is closed once the worker has ended.
	wake, quit, done chan struct{}
}

// A watchedVolume is a volume the watch is registered for the events of.
type watchedVolume struct {
	link    string
	reg, id uintptr
}

// WatchVolumes watches the machine's volumes until Stop: it calls
// changed, on a thread of its own, when a volume arrives or leaves, and
// when one gets or loses a file system, a letter or a mount point, or
// media, as a format, a letter assigned and a disc put in do. A burst of
// them, as one USB hub gives, calls it once each; the caller makes one
// look of them. It returns an error if it can't register for the
// volumes' arrival and removal. A volume whose own events it can't
// register for it tells failed of, and still says when that one leaves.
func WatchVolumes(changed func(), failed func(error)) (*VolumeWatch, error) {
	if err := procCMRegisterNotification.Find(); err != nil {
		return nil, err
	}
	w := &VolumeWatch{changed: changed, failed: failed, vols: map[string]*watchedVolume{},
		wake: make(chan struct{}, 1), quit: make(chan struct{}), done: make(chan struct{})}
	go w.work()
	f := &cmNotifyFilter{filterType: cmNotifyFilterTypeDeviceInterface}
	*(*windows.GUID)(unsafe.Pointer(&f.u[0])) = guidDevinterfaceVolume
	var err error
	if w.reg, w.id, err = register(f, w.onInterface); err != nil {
		w.mu.Lock()
		w.stopped = true
		w.mu.Unlock()
		close(w.quit)
		<-w.done
		return nil, fmt.Errorf("can't register for the volumes' arrival and removal: %w", err)
	}
	// The volumes there already, listed after their arrival is
	// registered for, so none arrives unwatched between the two. The
	// watch returns once it watches them.
	links, err := windows.CM_Get_Device_Interface_List("", &guidDevinterfaceVolume, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil {
		w.Stop()
		return nil, fmt.Errorf("can't list the volumes: %w", err)
	}
	for _, l := range links {
		if l != "" {
			w.later(func() { w.add(l) })
		}
	}
	added := make(chan struct{})
	w.later(func() { close(added) })
	<-added
	return w, nil
}

// Stop ends the watch, and its registrations. changed isn't called once
// it's returned.
func (w *VolumeWatch) Stop() {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return
	}
	w.stopped = true
	w.mu.Unlock()
	unregister(w.reg, w.id)
	close(w.quit)
	<-w.done
	w.mu.Lock()
	vols := w.vols
	w.vols = map[string]*watchedVolume{}
	w.mu.Unlock()
	for _, v := range vols {
		unregister(v.reg, v.id)
	}
}

// later queues task for the watch's worker, unless the watch is
// stopped.
func (w *VolumeWatch) later(task func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	w.queue = append(w.queue, task)
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// work runs the queued tasks, one at a time, in order, until the watch
// stops.
func (w *VolumeWatch) work() {
	defer close(w.done)
	for {
		select {
		case <-w.wake:
		case <-w.quit:
			return
		}
		for {
			w.mu.Lock()
			if w.stopped || len(w.queue) == 0 {
				w.mu.Unlock()
				break
			}
			task := w.queue[0]
			w.queue = w.queue[1:]
			w.mu.Unlock()
			task()
		}
	}
}

// onInterface handles the volume interface's notifications: a volume
// that arrives is watched, and one that leaves isn't.
func (w *VolumeWatch) onInterface(action uint32, data *cmNotifyEventData) {
	if data.filterType != cmNotifyFilterTypeDeviceInterface {
		return
	}
	link := windows.UTF16PtrToString(&data.link[0])
	switch action {
	case cmNotifyActionDeviceInterfaceArrival:
		w.later(func() { w.add(link) })
	case cmNotifyActionDeviceInterfaceRemoval:
		w.later(func() { w.remove(link) })
	default:
		return
	}
	w.changed()
}

// add watches the volume whose interface is link, unless it's watched.
// A volume it can't open or register for it tells failed of. Only the
// worker calls it.
func (w *VolumeWatch) add(link string) {
	key := strings.ToLower(link)
	w.mu.Lock()
	_, watched := w.vols[key]
	w.mu.Unlock()
	if watched {
		return
	}
	v, err := w.open(link)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_NO_SUCH_DEVICE) {
		// It left before it could be opened, which its removal says.
		return
	}
	if err != nil {
		w.failed(fmt.Errorf("can't watch the volume %s for a format or a new letter: %w", link, err))
		return
	}
	w.mu.Lock()
	w.vols[key] = v
	w.mu.Unlock()
}

// open registers for the events of the volume whose interface is link,
// through a handle to it, with no access, that it closes once the
// registration is made: the registration lasts without it, and no
// handle of the watch's holds an eject up.
func (w *VolumeWatch) open(link string) (*watchedVolume, error) {
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	v := &watchedVolume{link: link}
	f := &cmNotifyFilter{filterType: cmNotifyFilterTypeDeviceHandle}
	*(*windows.Handle)(unsafe.Pointer(&f.u[0])) = h
	if v.reg, v.id, err = register(f, func(action uint32, data *cmNotifyEventData) { w.onVolume(v, action, data) }); err != nil {
		return nil, err
	}
	return v, nil
}

// onVolume handles a watched volume's notifications. A removal carried
// out ends the volume's watch; one asked for that failed leaves it, as
// its registration still holds. Each of its own events that changes
// what it holds or how it's reached says it changed.
func (w *VolumeWatch) onVolume(v *watchedVolume, action uint32, data *cmNotifyEventData) {
	switch action {
	case cmNotifyActionDeviceRemovePending, cmNotifyActionDeviceRemoveComplete:
		w.later(func() { w.drop(v) })
		w.changed()
	case cmNotifyActionDeviceCustomEvent:
		if data.filterType == cmNotifyFilterTypeDeviceHandle && volumeEvent(data.guid) {
			w.changed()
		}
	}
}

// volumeEvent reports whether a volume's custom event g is one after
// which the watch says it changed (volumeEvents).
func volumeEvent(g windows.GUID) bool {
	for _, e := range volumeEvents {
		if e == g {
			return true
		}
	}
	return false
}

// remove ends the watch of the volume whose interface is link, which
// has left. Only the worker calls it.
func (w *VolumeWatch) remove(link string) {
	w.mu.Lock()
	v := w.vols[strings.ToLower(link)]
	w.mu.Unlock()
	if v != nil {
		w.drop(v)
	}
}

// drop ends the watch of v, if it's still the one watched for its
// interface. Only the worker calls it.
func (w *VolumeWatch) drop(v *watchedVolume) {
	key := strings.ToLower(v.link)
	w.mu.Lock()
	if w.vols[key] != v {
		w.mu.Unlock()
		return
	}
	delete(w.vols, key)
	w.mu.Unlock()
	unregister(v.reg, v.id)
}

// watched returns the symbolic links of the volumes watched, for tests.
func (w *VolumeWatch) watched() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var links []string
	for _, v := range w.vols {
		links = append(links, v.link)
	}
	return links
}
