//go:build unix

package flagdwasm

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// checkOwner refuses a directory that the process user does not own.
func checkOwner(info fs.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("its owner cannot be read")
	}
	if uid := os.Getuid(); int(st.Uid) != uid {
		return fmt.Errorf("is owned by user %d, not by the user %d the relay runs as", st.Uid, uid)
	}
	return nil
}
