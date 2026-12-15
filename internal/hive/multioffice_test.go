package hive

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

var herdrNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// herdr agent names are unique per server: an office's agents get its
// name in front (not default's), always within herdr's rule, and the
// mapping back finds the agent, a bare name from an older sb too.
func TestHerdrNames(t *testing.T) {
	all := func() []string { return []string{"god", "jim", "worker-with-a-long-name-t12"} }
	member := func(n string) bool { return slices.Contains(all(), n) }
	cases := []struct{ office, name, want string }{
		{DefaultOffice, "god", "god"},
		{"", "god", "god"},
		{"acme", "god", "acme_god"},
		{"my-app", "worker-jim", "my-app_worker-jim"},
	}
	for _, c := range cases {
		if got := HerdrName(c.office, c.name); got != c.want {
			t.Errorf("HerdrName(%q, %q) = %q, want %q", c.office, c.name, got, c.want)
		}
	}
	long := HerdrName("a-very-long-office-name-indeed", "worker-with-a-long-name-t12")
	if len(long) > HerdrNameMax || !herdrNameRe.MatchString(long) {
		t.Fatalf("long name %q breaks herdr's rule", long)
	}
	if long == HerdrName("a-very-long-office-name-indeed", "worker-with-a-long-name-t13") {
		t.Fatal("two long names collide")
	}
	if got := AgentFromHerdr("a-very-long-office-name-indeed", long, member, all); got != "worker-with-a-long-name-t12" {
		t.Fatalf("long name maps back to %q", got)
	}
	for _, c := range []struct{ office, herdr, want string }{
		{"acme", "acme_god", "god"},
		{"acme", "god", "god"}, // started by an older sb: still ours
		{"acme", "other_god", ""},
		{"acme", "acme_nobody", ""},
		{DefaultOffice, "god", "god"},
		{DefaultOffice, "acme_god", ""},
		{"acme", "", ""},
	} {
		if got := AgentFromHerdr(c.office, c.herdr, member, all); got != c.want {
			t.Errorf("AgentFromHerdr(%q, %q) = %q, want %q", c.office, c.herdr, got, c.want)
		}
	}
}

// Several offices are open at once in one herdr server; the active one is
// the last opened, and closing it makes the one before active.
func TestSeveralOfficesOpen(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_HIVE", "")
	for _, n := range []string{"acme", "beta"} {
		if _, err := CreateOffice("s", n, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	_ = SetActive("s", "acme", "srv")
	_ = SetActive("s", "beta", "srv")
	_ = SetActive("s", "acme", "srv") // again: not twice in the list
	if got := OpenOffices("s", "srv"); !slices.Equal(got, []string{"acme", "beta"}) {
		t.Fatalf("open: %v", got)
	}
	if ActiveOffice("s", "srv") != "acme" || !IsOpen("s", "beta", "srv") {
		t.Fatal("active or open lost")
	}
	_ = ClearActive("s", "acme")
	if ActiveOffice("s", "srv") != "beta" || IsOpen("s", "acme", "srv") || !IsOpen("s", "beta", "srv") {
		t.Fatalf("after closing acme: active %q, open %v", ActiveOffice("s", "srv"), OpenOffices("s", "srv"))
	}
	if OpenOffices("s", "srv-2") != nil || IsOpen("s", "beta", "srv-2") {
		t.Fatal("a restarted herdr server must see no office open")
	}
	_ = SetActive("s", "acme", "srv-2")
	if got := OpenOffices("s", "srv-2"); !slices.Equal(got, []string{"acme"}) {
		t.Fatalf("offices of an earlier server stayed open: %v", got)
	}
	_ = ClearActive("s", "acme")
	if ActiveOffice("s", "srv-2") != "" || len(OpenOffices("s", "srv-2")) != 0 {
		t.Fatal("closing the last office left one open")
	}
}

// An offices.json from before offices ran side by side (only "active")
// still says which office is open.
func TestOldOfficesStateStillOpen(t *testing.T) {
	t.Setenv("SB_HOME", t.TempDir())
	if _, err := CreateOffice("s", "acme", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath("s"), []byte(`{"active":"acme","server":"srv"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsOpen("s", "acme", "srv") || ActiveOffice("s", "srv") != "acme" {
		t.Fatal("the old state lost its open office")
	}
	_ = SetActive("s", "beta-not-made", "srv")
	if got := OpenOffices("s", "srv"); !slices.Equal(got, []string{"acme"}) {
		t.Fatalf("open: %v (an office with no hive is not listed)", got)
	}
}
