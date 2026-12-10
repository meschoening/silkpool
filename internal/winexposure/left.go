package winexposure

import "errors"

// ErrLeft is why RemoveFolderIf leaves a folder for good: it isn't the
// one Silkpool made, or something's in it. Any other failure, such as a
// program holding it open, may pass, and is worth trying again.
var ErrLeft = errors.New("it isn't the empty folder Silkpool made, so it's left")
