package procinfo

import (
	"os"
	"testing"
	"time"
)

const psSample = `    1     0     1 Mon Dec 15 08:00:01 2026 /sbin/launchd
  412   400   412 Mon Dec  7 09:05:03 2026 /Users/me/.local/bin/sb manage --dashboard
  500   412   500 Mon Dec 15 10:11:12 2026 /usr/bin/sandbox-exec -f /tmp/p.sb claude --flag
garbage line
  501   500   501 Not a date at all here /bin/x
`

func TestParsePs(t *testing.T) {
	loc := time.UTC
	ps := ParsePs([]byte(psSample), loc)
	if len(ps) != 3 {
		t.Fatalf("%+v", ps)
	}
	if ps[1].PID != 412 || ps[1].PPID != 400 || ps[1].PGID != 412 || ps[1].Args[0] != "/Users/me/.local/bin/sb" || ps[1].Args[2] != "--dashboard" {
		t.Fatalf("%+v", ps[1])
	}
	if want := time.Date(2026, 12, 7, 9, 5, 3, 0, loc); !ps[1].Start.Equal(want) {
		t.Fatalf("start %v want %v", ps[1].Start, want)
	}
	if got := Leader(ps, 412); got != 500 {
		t.Fatalf("leader %d", got)
	}
	if got := Leader(ps, 1); got != 0 {
		t.Fatalf("leader %d", got)
	}
}

func TestLeaderIgnoresSameGroup(t *testing.T) {
	ps := []Proc{{PID: 10, PPID: 1, PGID: 10}, {PID: 11, PPID: 10, PGID: 10}, {PID: 12, PPID: 10, PGID: 12}}
	if got := Leader(ps, 10); got != 12 {
		t.Fatal(got)
	}
}

// The real thing on this OS: this very process is in the list, and its
// command line and start time are readable where ps/proc allow.
func TestSelfIsListed(t *testing.T) {
	ps, err := All()
	if err != nil {
		t.Skip("cannot list processes here: ", err)
	}
	found := false
	for _, p := range ps {
		if p.PID == os.Getpid() {
			found = true
			if p.PPID != os.Getppid() {
				t.Fatalf("ppid %d want %d", p.PPID, os.Getppid())
			}
		}
	}
	if !found {
		t.Fatal("this process is not listed")
	}
	if args, err := Cmdline(os.Getpid()); err != nil || len(args) == 0 {
		t.Fatal(args, err)
	}
}
