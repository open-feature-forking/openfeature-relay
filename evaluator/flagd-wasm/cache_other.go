//go:build !unix

package flagdwasm

import (
	"errors"
	"io/fs"
)

// checkOwner refuses the compilation cache where the owner and the mode of a directory cannot be checked.
func checkOwner(fs.FileInfo) error {
	return errors.New("a compilation cache directory is supported on Unix systems only")
}
