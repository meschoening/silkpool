//go:build windows || darwin

package slot

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/meschoening/silkpool/internal/node"
)

// driveReport is what the latest exposure check found on the drives other
// than the system drive, which closes no slot (node.Drives, ADR 0027):
// whether a check has run since the agent started, and whether Drives has
// reported what it found.
type driveReport struct {
	// checking is held throughout each check of the drives, so they take
	// turns: neither blocks a drive by what the other has since changed.
	checking          sync.Mutex
	mu                sync.Mutex
	found             node.Drives
	checked, reported bool
	// allowed are the volume IDs of the drives the operator allowed for
	// jobs (AllowDrives).
	allowed []string
}

// allows reports whether the drive whose volume's ID is id is allowed for
// jobs.
func (d *driveReport) allows(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.allowsLocked(id)
}

// allowsLocked is allows, with d.mu held.
func (d *driveReport) allowsLocked(id string) bool {
	return id != "" && slices.ContainsFunc(d.allowed, func(a string) bool { return strings.EqualFold(a, id) })
}

// take is what the latest check found, for its caller to report, so
// Drives doesn't.
func (d *driveReport) take() node.Drives {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reported = true
	return d.found
}

// keep keeps what a check found, for Drives to report if it's news.
func (d *driveReport) keep(found node.Drives) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.checked || !slices.Equal(found.Open, d.found.Open) || found.Readable != d.found.Readable ||
		found.System != d.found.System || !slices.Equal(found.Volumes, d.found.Volumes) {
		d.found, d.checked, d.reported = found, true, false
	}
}

// Drives returns what the latest exposure check found on the drives
// other than the system drive, open drives and entries the guard left
// readable, which closed no slot (node.Drives, ADR 0027): once after the
// agent's first check, and again whenever a check finds otherwise.
func (s *Slots) Drives() (node.Drives, bool) {
	s.drives.mu.Lock()
	defer s.drives.mu.Unlock()
	if !s.drives.checked || s.drives.reported {
		return node.Drives{}, false
	}
	s.drives.reported = true
	return s.drives.found, true
}

// openLedger opens the ledger of what Silkpool guards, at path, to append
// to it (noteLine). A last line an agent cut short it ends first, so the
// next line is whole.
func openLedger(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err = f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			_, err = f.Write([]byte("\n"))
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// noteLine appends line to the ledger f. It's on the disk before the
// guard it records is put, so no guard outlives its record.
func noteLine(f *os.File, line []byte) error {
	_, err := f.Write(line)
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		return fmt.Errorf("can't record what Silkpool guards: %w", err)
	}
	return nil
}
