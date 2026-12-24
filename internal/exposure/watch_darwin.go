package exposure

import (
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sys/unix"
)

// What the kernel says of its file systems through EVFILT_FS, from
// sys/mount.h, after which the watch says they changed: one mounted, one
// unmounted, and one whose mount changed, as its ownership turned on or
// off, or a rename that moves its folder in /Volumes, does. It also says
// when a disk runs low on space, or a server stops answering, which
// change no drive.
const (
	vqMount   = 0x8
	vqUnmount = 0x10
	vqUpdate  = 0x100
)

// WatchMounts watches the Mac's volumes until stop: it calls changed, on
// a thread of its own, when one is mounted or unmounted, as a reformat
// does both, when one's ownership is turned on or off, and when one in
// /Volumes is renamed (ADR 0027, #521). The kernel doesn't say when one
// that's mounted elsewhere is renamed. Those that come together may call it once;
// the caller makes one look of a burst. It returns why it can't watch, or
// tells failed if it can't go on. stop returns once changed is called no
// more.
//
// It asks the kernel, through a kqueue, of every file system at once: it
// opens nothing on any volume, so it never holds an eject up.
func WatchMounts(changed func(), failed func(error)) (stop func(), err error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, fmt.Errorf("kqueue: %w", err)
	}
	// The user event is stop's, to end the wait below.
	for _, filter := range []int16{unix.EVFILT_FS, unix.EVFILT_USER} {
		if err := tell(kq, unix.Kevent_t{Filter: filter, Flags: unix.EV_ADD | unix.EV_CLEAR}); err != nil {
			unix.Close(kq)
			return nil, fmt.Errorf("can't register for the volumes' changes: kevent: %w", err)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		events := make([]unix.Kevent_t, 2)
		for {
			n, err := unix.Kevent(kq, nil, events, nil)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				failed(fmt.Errorf("can't wait for the volumes' changes: kevent: %w", err))
				return
			}
			for _, e := range events[:n] {
				if e.Filter == unix.EVFILT_USER {
					return
				}
				if e.Fflags&(vqMount|vqUnmount|vqUpdate) != 0 {
					changed()
				}
			}
		}
	}()
	return sync.OnceFunc(func() {
		tell(kq, unix.Kevent_t{Filter: unix.EVFILT_USER, Fflags: unix.NOTE_TRIGGER})
		<-done
		unix.Close(kq)
	}), nil
}

// tell makes the change e to the kqueue kq, which an interrupted call has
// made too.
func tell(kq int, e unix.Kevent_t) error {
	if _, err := unix.Kevent(kq, []unix.Kevent_t{e}, nil, nil); err != nil && !errors.Is(err, unix.EINTR) {
		return err
	}
	return nil
}
