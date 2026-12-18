package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestOfficeProjectsCommand(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	h, err := hive.Open(filepath.Join(t.TempDir(), "hive"))
	if err != nil {
		t.Fatal(err)
	}
	front, back := t.TempDir(), t.TempDir()
	var out bytes.Buffer
	for _, a := range [][]string{{"add", front}, {"add", back}, {"add", back}} {
		out.Reset()
		if err := cmdOfficeProjects(&out, h, a); err != nil {
			t.Fatal(a, err)
		}
	}
	if d := h.Office().ProjectDirs(); len(d) != 2 || d[0] != front || !strings.Contains(out.String(), "(main") {
		t.Fatalf("%v\n%s", d, out.String())
	}
	if err := cmdOfficeProjects(&out, h, []string{"add", filepath.Join(back, "nope")}); err == nil {
		t.Fatal("a missing folder was added")
	}
	if err := cmdOfficeProjects(&out, h, []string{"remove", front}); err == nil {
		t.Fatal("the main project was removed")
	}
	if err := cmdOfficeProjects(&out, h, []string{"rm", back}); err != nil || len(h.Office().ProjectDirs()) != 1 {
		t.Fatal(err, h.Office().ProjectDirs())
	}
}
