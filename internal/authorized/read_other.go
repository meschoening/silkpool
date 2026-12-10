//go:build !windows

package authorized

import (
	"io"
	"os"
)

// readList reads the list file at path.
func readList(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}
