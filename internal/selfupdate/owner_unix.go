//go:build !windows

package selfupdate

import (
	"fmt"
	"os"
	"syscall"
)

// rootUID is replaced by tests.
var rootUID uint32

// onlyRoot: the helper runs as root, so nobody else may be able to change what it starts and swaps.
func onlyRoot(paths ...string) error {
	for _, p := range paths {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if s, ok := st.Sys().(*syscall.Stat_t); !ok || s.Uid != rootUID || st.Mode().Perm()&0o022 != 0 || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s muss root gehören und darf für andere nicht beschreibbar sein", p)
		}
	}
	return nil
}
