package hive

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// MaxSockPath is how long a unix socket path may be here. macOS allows 104
// bytes in sun_path (Linux 108) including the NUL: 100 keeps clear of both.
const MaxSockPath = 100

// longestSockName is the longest file name sb makes in the run folder:
// 16 hex digits (the gateway; the others a letter and 14), ".sock".
const longestSockName = 16 + len(".sock")

// RunDir is the folder of sb's unix sockets (gateway, ssh relay, docker
// proxy, herdr proxy): <state>/run when its sockets fit a unix socket path,
// else a shorter folder of this user: ~/.sb/run, then /tmp/sb-<uid>/run
// (only when that folder is this user's and private). A long $HOME (macOS
// home folders, SB_HOME in a deep project) must not make a socket fail to
// bind: sun_path is 104 bytes on macOS.
func RunDir() string {
	return pickRunDir(filepath.Join(StateBase(), "run"), os.UserHomeDir, os.Getuid())
}

func pickRunDir(primary string, userHome func() (string, error), uid int) string {
	fits := func(d string) bool { return len(d)+1+longestSockName <= MaxSockPath }
	if fits(primary) {
		return primary
	}
	if home, err := userHome(); err == nil {
		if d := filepath.Join(home, ".sb", "run"); fits(d) {
			return d
		}
	}
	d := filepath.Join(os.TempDir(), "sb-"+strconv.Itoa(uid), "run")
	if !fits(d) {
		d = filepath.Join("/tmp", "sb-"+strconv.Itoa(uid), "run")
	}
	if fits(d) && privateOwnDir(filepath.Dir(d), uid) {
		return d
	}
	return primary // too long, but nothing safer: the bind will say so
}

// privateOwnDir makes dir (0700) when missing, and says whether it is a real
// folder (no symlink) of uid that nobody else can write.
func privateOwnDir(dir string, uid int) bool {
	_ = os.MkdirAll(dir, 0o700)
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0o022 != 0 {
		return false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == uid
}
