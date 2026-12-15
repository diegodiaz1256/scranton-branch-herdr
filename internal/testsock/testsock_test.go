package testsock

import "testing"

func TestShort(t *testing.T) {
	if p := Path(t, "a-rather-long-socket-name.sock"); len(p) > 100 {
		t.Fatal(len(p), p)
	}
}
