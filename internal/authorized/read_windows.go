package authorized

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// readList reads the list file at path, sharing it for deletion too, so
// a hook reading it as a job starts never keeps the agent from renaming
// a new list into its place: Go's own open doesn't share deletion.
func readList(path string) ([]byte, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}
