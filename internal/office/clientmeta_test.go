package office

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// The compact portrait decodes back to the same pixels: a palette, then
// one key per pixel ('.' transparent).
func TestAvatarCompact(t *testing.T) {
	a := avatar.Of("jim", "qa tester", "claude", avatar.Nerd)
	parts := strings.SplitN(a.Compact(), ";", 3)
	if len(parts) != 3 || parts[0] != "14x14" || len(parts[2]) != 14*14 {
		t.Fatalf("compact %q", a.Compact())
	}
	pal := strings.Split(parts[1], ",")
	const keys = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	want := a.Pixels()
	for i, k := range parts[2] {
		got := ""
		if k != '.' {
			got = pal[strings.IndexRune(keys, k)]
		}
		if got != want[i/14][i%14] {
			t.Fatalf("pixel %d: %q, want %q", i, got, want[i/14][i%14])
		}
	}
}

// A live agent's tokens carry its sb name, engine, state and portrait;
// a waiting permission request makes its state "approval".
func TestAgentTokens(t *testing.T) {
	h, _ := testHive(t)
	now := time.Now()
	tok := agentTokens(h, "god", herdr.Agent{Status: "idle"}, 0, now)
	if tok["sb_name"] != "god" || tok["sb_state"] != "idle" || tok["sb_asking"] != "0" || tok["sb_avatar_color"] != "#ffd700" {
		t.Fatalf("tokens %v", tok)
	}
	if s := agentState(h, "god", "working", 2, now); s != "approval" {
		t.Fatalf("asking: %s", s)
	}
	if s := agentState(h, "god", "unknown", 0, now); s != "starting" {
		t.Fatalf("unknown: %s", s)
	}
	if len(tok) > 16 {
		t.Fatalf("%d tokens: herdr takes 16 per report", len(tok))
	}
}

// joinToken is what a client does: name, name_2, … until one is missing.
func joinToken(tok map[string]string, name string) string {
	s := tok[name]
	for i := 2; tok[name+"_"+strconv.Itoa(i)] != ""; i++ {
		s += tok[name+"_"+strconv.Itoa(i)]
	}
	return s
}

// The long tokens reach a client whole through a herdr that cuts each value
// at 80 characters, and a shorter value leaves nothing of the longer one.
func TestLongTokensArriveWhole(t *testing.T) {
	c, f, h := openTestOffice(t)
	_ = h.UpdateOffice(func(o *hive.Office) { o.Workspace = "w1" })
	read := func(id, name string) string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return joinToken(f.tokens[id], name)
	}
	offices := func() (out []officeToken) {
		t.Helper()
		if s := read("w1", "sb_offices"); json.Unmarshal([]byte(s), &out) != nil {
			t.Fatalf("not JSON: %s", s)
		}
		return out
	}
	for i := range 6 {
		if _, err := hive.CreateOffice(Session(c), fmt.Sprintf("side-project-%d", i), t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	ReportOfficeMeta(c, h)
	for _, n := range []string{"god", "jim"} {
		want := AvatarOf(h, n).Compact()
		if got := read("p-"+n, "sb_avatar"); len(want) <= tokenMax || got != want {
			t.Fatalf("%s: %q, want %q", n, got, want)
		}
	}
	if o := offices(); len(o) != 7 || o[0].Name != "acme" || !o[0].Open || o[0].Workspace != "w1" {
		t.Fatalf("offices %+v", o)
	}
	for i := range 20 { // more than fit: the running one stays, the JSON is valid
		_, _ = hive.CreateOffice(Session(c), fmt.Sprintf("another-long-project-%d", i), t.TempDir())
	}
	ReportOfficeMeta(c, h)
	if o := offices(); len(o) < 8 || len(o) >= 27 || o[0].Name != "acme" {
		t.Fatalf("%d offices, first %+v", len(o), o[0])
	}
	_ = c.ReportWorkspaceMetadata("w1", splitToken("sb_offices", "[]", officesParts))
	if o := offices(); len(o) != 0 {
		t.Fatalf("left over: %+v", o)
	}
}
