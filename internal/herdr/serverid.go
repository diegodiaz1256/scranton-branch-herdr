package herdr

import (
	"fmt"
	"os"
	"syscall"
)

func serverID(st os.FileInfo) string {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%d", s.Dev, s.Ino, st.ModTime().UnixNano())
	}
	return fmt.Sprint(st.ModTime().UnixNano())
}
