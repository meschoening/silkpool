package winexposure

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// Reaches checks that the account, acting as account, a token without
// bypassing traverse checking as a slot's runner has (ADR 0020), can
// open the folder at path to list it and make files and folders in it,
// as a job using it must: every folder on its way must let the account
// pass through. It fails, naming path, if it can't.
func Reaches(account windows.Token, path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return onThread(account, func(t *thread) error {
		if err := t.asAccount(); err != nil {
			return err
		}
		h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY|fileAddFile|fileAddSubdirectory|windows.SYNCHRONIZE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if serr := t.asSelf(); serr != nil {
			if err == nil {
				windows.CloseHandle(h)
			}
			return serr
		}
		if err != nil {
			return fmt.Errorf("the service account can't reach %s, which its jobs use: %w", path, err)
		}
		return windows.CloseHandle(h)
	})
}
