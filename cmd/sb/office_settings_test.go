package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func TestOfficeSettingsCLI(t *testing.T) {
	_, h, _ := delivsModel(t, map[string]string{"a.md": "x"})
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := officeSettings(&b, strings.NewReader("Answer in Spanish.\nNever push to main.\n"), h, args)
		return b.String(), err
	}
	out, err := run("--power", "fire=on,docker=on", "--power", "edit=off", "--rules-file", "-", "--agent-cap", "$5", "--auto-hires", "on", "--breaker", "halt")
	if err != nil {
		t.Fatal(err)
	}
	o := h.Office()
	if p := o.Powers(); p != (hive.GodPowers{Start: true, Pause: true, Fire: true, Docker: true}) {
		t.Fatalf("%+v", p)
	}
	if o.Instructions != "Answer in Spanish.\nNever push to main." || o.CostCapUSD != 5 || !o.AutoApproveHires || o.BreakerLadder != "halt" {
		t.Fatalf("%+v", o)
	}
	if !strings.Contains(out, "start, pause, fire, docker") || !strings.Contains(out, "Never push to main.") {
		t.Fatal(out)
	}
	if _, err := run("--add-rule", "Small commits."); err != nil || !strings.HasSuffix(h.Office().Instructions, "\nSmall commits.") {
		t.Fatal(err, h.Office().Instructions)
	}
	if out, err := run("--json"); err != nil || !strings.Contains(out, `"fire": true`) {
		t.Fatal(out, err)
	}
	// A bad value saves nothing of the call.
	for _, bad := range [][]string{{"--rules", "x", "--power", "fly=on"}, {"--rules", "x", "--agent-cap", "lots"}, {"--rules", "x", "--breaker", "run"}} {
		if _, err := run(bad...); err == nil || h.Office().Instructions == "x" {
			t.Fatalf("%v: %v", bad, err)
		}
	}
	t.Setenv("SB_AGENT", "jim")
	if _, err := run("--power", "all=on"); err == nil || h.Office().Powers().Git {
		t.Fatal("an agent gave itself powers")
	}
	if _, err := run(); err != nil {
		t.Fatal("an agent may read them:", err)
	}
}

func TestDoctorOffice(t *testing.T) {
	_, h, _ := delivsModel(t, map[string]string{"a.md": "x"})
	if err := office.SaveConnectors(h, map[string]office.Connector{"bad": {Type: "stdio", Command: "/nonexistent/server"}}); err != nil {
		t.Fatal(err)
	}
	_ = connect.Test(h, "bad", time.Second)
	_ = os.WriteFile(h.Root+"/x", nil, 0o644)
	e, _ := fakeDoctor(t)
	e.offices = func() []*hive.Hive { return []*hive.Hive{h} }
	checks := runDoctor(e)
	name := "connector bad " + h.Name()
	if level(checks, name) != docWarn {
		t.Fatalf("%+v", checks)
	}
	var b bytes.Buffer
	printDoctor(&b, checks)
	if !strings.Contains(b.String(), "sb connectors test bad") || !strings.Contains(b.String(), "sb doctor --fix") {
		t.Fatal(b.String())
	}
	b.Reset()
	if repairDoctor(&b, checks) == 0 || !strings.Contains(b.String(), "still fails") {
		t.Fatal(b.String())
	}
}
