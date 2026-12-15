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
	d, _ := filepath.EvalSymlinks(t.TempDir()) // macOS: /var is /private/var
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

// A file under a linked folder (/var/run -> /run): the mount point is the
// real path, never one through the link.
func TestHideThroughLinkedFolder(t *testing.T) {
	d, _ := filepath.EvalSymlinks(t.TempDir())
	run := filepath.Join(d, "run")
	_ = os.Mkdir(run, 0o755)
	_ = os.Mkdir(filepath.Join(d, "var"), 0o755)
	_ = os.Symlink(run, filepath.Join(d, "var", "run"))
	sock, real := filepath.Join(d, "var", "run", "docker.sock"), filepath.Join(run, "docker.sock")
	_ = os.WriteFile(real, nil, 0o600)
	if m := mountPoint(sock); m != real {
		t.Fatal("mount point:", m)
	}
	ex := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	args := BwrapArgs(Profile{HideFiles: []string{sock}}, ex)
	if slices.Contains(args, sock) || !slices.Contains(args, real) {
		t.Fatal("bwrap mounts through the link:", args)
	}
}
