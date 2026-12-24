package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/wording"
)

// A node's drives are in "An attached drive never closes a node's
// slots", ADR 0027 (#512): each attached drive but the system drive is
// blocked, allowed or open. Only the node itself allows a drive for
// jobs, or blocks it again, which the CLI is; any administrator may,
// without elevating, since that account can read the drive already. The
// control channel checks the drives before an allow or a block, so the
// node names the drive among those attached now, and after it, so the
// drive is guarded, or its guards are off, before the command returns.

// drivesUsage is every form of drives.
const drivesUsage = `silkpool drives [--json]
       silkpool drives allow <drive> [--json]
       silkpool drives block <drive> [--json]`

// drivesJSON is the drives as `silkpool drives --json` prints them.
type drivesJSON struct {
	Drives []driveJSON `json:"drives"`
}

// driveJSON is one drive as --json prints it: its letter or mount
// point, label, file system and volume ID, whether it's blocked,
// allowed or open, whether it's the system drive, and whether it's
// attached.
type driveJSON struct {
	Name       string `json:"name,omitempty"`
	Label      string `json:"label,omitempty"`
	FileSystem string `json:"file_system,omitempty"`
	ID         string `json:"id,omitempty"`
	State      string `json:"state"`
	System     bool   `json:"system,omitempty"`
	Attached   bool   `json:"attached"`
	Note       string `json:"note,omitempty"`
}

// runDrives lists the node's drives, or allows one for jobs, or blocks
// it again.
func runDrives(ctx context.Context, s *session, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "allow", "block":
			return driveSet(ctx, s, args[0], args[1:])
		}
	}
	fs := s.flags("drives", drivesUsage)
	if _, code, ok := s.parse(fs, args, 0); !ok {
		return code
	}
	if code := s.connect(ctx, false); code != ExitOK {
		return code
	}
	// The list is of the drives as they are now, not as the latest
	// slot's preparation found them.
	if err := s.client.CheckDrives(ctx); err != nil {
		return s.failed(err)
	}
	r, code := s.readStatus(ctx)
	if code != ExitOK {
		return code
	}
	if code := s.enrolled(r); code != ExitOK {
		return code
	}
	lines := r.view.Drives()
	if s.json {
		out := drivesJSON{Drives: []driveJSON{}}
		for i, l := range lines {
			attached := i == 0 || slices.ContainsFunc(r.node.Drives.Volumes, func(v node.Volume) bool { return strings.EqualFold(v.ID, l.ID) })
			out.Drives = append(out.Drives, driveJSON{Name: l.Name, Label: l.Label, FileSystem: l.FileSystem, ID: l.ID, State: l.State,
				System: i == 0, Attached: attached, Note: l.Note})
		}
		s.printJSON(out)
		return ExitOK
	}
	fmt.Fprintln(s.env.Stdout, drivesTable(lines))
	return ExitOK
}

// drivesTable is the drives as `silkpool drives` prints them: a line
// each, with its letter, label, file system, state and ID, and a note
// below a drive that has one.
func drivesTable(lines []wording.DriveLine) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "DRIVE\tLABEL\tFILE SYSTEM\tSTATE\tID")
	for _, l := range lines {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", dash(l.Name), dash(l.Label), dash(l.FileSystem), l.State, dash(l.ID))
	}
	w.Flush()
	out := strings.TrimRight(b.String(), "\n")
	var notes []string
	for _, l := range lines {
		if l.Note != "" {
			notes = append(notes, l.Note)
		}
	}
	if len(notes) > 0 {
		out += "\n\n" + strings.Join(notes, "\n")
	}
	return out
}

// dash is s, or a dash for an empty column.
func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// driveSet allows the drive the operator named for jobs, or blocks it
// again, and says what it left.
func driveSet(ctx context.Context, s *session, form string, args []string) int {
	fs := s.flags("drives "+form, "silkpool drives "+form+" <drive> [--json]")
	pos, code, ok := s.parse(fs, args, 1)
	if !ok {
		return code
	}
	if code := s.connect(ctx, false); code != ExitOK {
		return code
	}
	r, code := s.readStatus(ctx)
	if code != ExitOK {
		return code
	}
	if code := s.enrolled(r); code != ExitOK {
		return code
	}
	named := availability.AllowedDrive{Name: pos[0]}
	var e availability.Event = availability.AllowDrive{Drive: named}
	if form == "block" {
		e = availability.BlockDrive{Drive: named}
	}
	_, left, code := s.command(ctx, r, e, false)
	if code != ExitOK || s.json {
		return code
	}
	// What the drive is now, and what the check after the command found
	// of it, come from a read after it; if that read fails once the
	// command has applied, the words name the drive as the operator did.
	now := r.node
	now.Availability = left
	if st, err := s.client.Status(ctx); err == nil {
		if n, err := decode(st); err == nil {
			now = n.node
			now.Availability = left
		}
	}
	// A drive just blocked that's away is known only as the node knew it
	// before.
	drive, ok := now.FindDrive(named)
	if !ok {
		if drive, ok = r.node.FindDrive(named); !ok {
			drive = named
		}
	}
	if form == "allow" {
		fmt.Fprintln(s.env.Stdout, wording.DriveAllowedNow(drive))
		return ExitOK
	}
	var vol *node.Volume
	for i, v := range now.Drives.Volumes {
		if strings.EqualFold(v.ID, drive.ID) && (v.ID != "" || v.Name == drive.Name) {
			vol = &now.Drives.Volumes[i]
		}
	}
	fmt.Fprintln(s.env.Stdout, wording.DriveBlockedNow(drive, vol, now.Machine.MacOS))
	return ExitOK
}
