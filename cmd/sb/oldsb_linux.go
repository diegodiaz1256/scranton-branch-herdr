package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// oldSbProcs: this user's sb processes still running a replaced binary
// (Linux: /proc/<pid>/exe says "(deleted)"; the environment is readable).
func oldSbProcs() []oldProc {
	self := newSelfBin()
	if self.path == "" {
		return nil
	}
	want := self.path + " (deleted)"
	ents, _ := os.ReadDir("/proc")
	var out []oldProc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		if exe, err := os.Readlink(filepath.Join(dir, "exe")); err != nil || exe != want {
			continue
		}
		p := oldProc{pid: pid, env: map[string]string{}, envKnown: true}
		if b, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
			p.args = strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		}
		if b, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
			for _, kv := range bytes.Split(b, []byte{0}) {
				if k, v, ok := strings.Cut(string(kv), "="); ok && (k == "HERDR_PANE_ID" || k == "SB_WORKSPACE" || k == "SB_DASHBOARD") {
					p.env[k] = v
				}
			}
		}
		out = append(out, p)
	}
	return out
}
