package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A credentials folder that is a symlink (WSL: ~/.aws -> /mnt/c/...) is
// hidden at its target: bwrap cannot mount over a symlink.
func TestHideSymlinkTarget(t *testing.T) {
	d := t.TempDir()
	real, file := filepath.Join(d, "real-aws"), filepath.Join(d, "real-token")
	_ = os.Mkdir(real, 0o700)
	_ = os.WriteFile(file, []byte("x"), 0o600)
	link, flink, broken := filepath.Join(d, ".aws"), filepath.Join(d, ".token"), filepath.Join(d, ".gone")
	_ = os.Symlink(real, link)
	_ = os.Symlink(file, flink)
	_ = os.Symlink(filepath.Join(d, "nowhere"), broken)
	if m := mountPoint(link); m != real {
		t.Fatal("folder link:", m)
	}
	if m := mountPoint(flink); m != file {
		t.Fatal("file link:", m)
	}
	if m := mountPoint(broken); m != "" {
		t.Fatal("a broken link hides nothing")
	}
	if m := mountPoint(real); m != real {
		t.Fatal("plain folder:", m)
	}
	ex := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	args := BwrapArgs(Profile{Hide: []string{link, broken}, HideFiles: []string{flink}}, ex)
	if i := slices.Index(args, real); i < 1 || args[i-1] != "--tmpfs" {
		t.Fatal("tmpfs over the target:", args)
	}
	if slices.Contains(args, link) || slices.Contains(args, broken) {
		t.Fatal("never a mount on a link:", args)
	}
	if i := slices.Index(args, file); i < 2 || args[i-1] != "/dev/null" {
		t.Fatal("/dev/null over the file's target:", args)
	}
}
