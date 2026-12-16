package policy

import (
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

func withIntake(t *testing.T, rules ...string) (*hive.Hive, *Policy) {
	t.Helper()
	h, p := setup(t)
	p, _ = Load(h)
	for _, r := range rules {
		rule, err := ParseIntakeRule(p, strings.Fields(r))
		if err != nil {
			t.Fatalf("%q: %v", r, err)
		}
		p.Intake = append(p.Intake, rule)
	}
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = Load(h)
	return h, p
}

func TestIntakeRuleSyntaxAndValidation(t *testing.T) {
	p, _ := Parse([]byte(yamlPolicy))
	for _, ok := range []string{
		"from human", "from connector when label>=confidential", "from trigger:jira to god when detected",
		"to agent:conf", "from=agent:conf to=god when=always", "when detected",
	} {
		if _, err := ParseIntakeRule(p, strings.Fields(ok)); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "from nobody", "from human:ann", "to everyone", "to agent:", "when sometimes", "when label>=secret", "from", "frm connector",
	} {
		if _, err := ParseIntakeRule(p, strings.Fields(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// The file schema: YAML section, validated, shown in the diff.
	src := yamlPolicy + "intake:\n  - {from: connector, when: \"label>=confidential\"}\n  - from: trigger:jira\n    to: god\n    when: detected\n"
	np, err := Parse([]byte(src))
	if err != nil || len(np.Intake) != 2 || np.Intake[1].From != "trigger:jira" {
		t.Fatalf("%v %+v", err, np)
	}
	old, _ := Parse([]byte(yamlPolicy))
	found := false
	for _, l := range Diff(old, np) {
		if strings.HasPrefix(l, "+ intake.1.from") {
			found = true
		}
	}
	if !found {
		t.Fatalf("diff: %v", Diff(old, np))
	}
	if _, err := Parse([]byte(yamlPolicy + "intake:\n  - {from: connector, when: \"label>=nope\"}\n")); err == nil {
		t.Fatal("unknown level in a rule accepted")
	}
	if _, err := Parse([]byte(yamlPolicy + "intake:\n  - {frm: connector}\n")); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestIntakeMatch(t *testing.T) {
	h, p := withIntake(t,
		"from connector:crm to god",
		"from connector when label>=confidential",
		"from trigger:jira when detected",
		"from human to agent:pub when always")
	yes := func() bool { return true }
	no := func() bool { return false }
	for _, c := range []struct {
		src   Source
		to    string
		found func() bool
		want  int
	}{
		{Source{"connector", "crm"}, "god", no, 0},
		{Source{"connector", "crm"}, "pub", no, 1},   // crm is labelled confidential
		{Source{"connector", "wiki"}, "pub", no, -1}, // unlabelled: internal, below
		{Source{"trigger", "jira"}, "god", no, -1},   // nothing detected
		{Source{"trigger", "jira"}, "god", yes, 2},   // detected
		{Source{"trigger", "other"}, "god", yes, -1}, // another trigger
		{Source{"human", ""}, "pub", no, 3},
		{Source{"human", ""}, "god", no, -1},
	} {
		if got := p.IntakeMatch(h, c.src, c.to, c.found); got != c.want {
			t.Errorf("%v -> %s: %d, want %d", c.src, c.to, got, c.want)
		}
	}
}

func TestIntakeMailHoldApproveRedactedRerouteReject(t *testing.T) {
	h, _ := withIntake(t, "from human to god when detected", "from trigger:jira")
	send := func(from, to, subj, body string, extra map[string]any) {
		m := map[string]any{"to": to, "act": "inform", "subject": subj, "body": body}
		for k, v := range extra {
			m[k] = v
		}
		h.Send(m, from, nil)
	}
	// Nothing detected: delivered. Default holds nothing for other mail.
	send("human", "god", "hi", "please look at the plan", nil)
	send("pub", "god", "agent mail", "mail ana@corp.es", nil)
	if n := len(inbox(h, "god")); n != 2 || len(Signoffs(h, false)) != 0 {
		t.Fatalf("held what no rule names: %d", n)
	}
	// Detected from the human: held, not delivered.
	send("human", "god", "customer", "write to ana@corp.es about Acme Corp", nil)
	if len(inbox(h, "god")) != 2 {
		t.Fatal("held mail was delivered")
	}
	items := Signoffs(h, false)
	if len(items) != 1 || items[0].Kind != KindIntake || items[0].Source != "human" || items[0].To != "god" ||
		items[0].Entities["email"] != 1 || items[0].Entities["customer"] != 1 || items[0].Rule == "" || items[0].Suggested != "confidential" ||
		strings.Contains(items[0].Body, "ana@corp.es") || items[0].ToLevel != "restricted" {
		t.Fatalf("item: %+v", items)
	}
	// The audit and the office log carry counts, never values.
	for _, l := range AuditTail(h, 50) {
		if strings.Contains(l, "ana@corp.es") || strings.Contains(l, "Acme") {
			t.Fatalf("value in the audit: %s", l)
		}
	}
	// Approve as is: the original text.
	if err := Release(h, items[0].ID, Decision{}, "me"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(h, "god"); len(got) != 3 || !strings.Contains(got[2].Body, "ana@corp.es") {
		t.Fatalf("approve as is: %+v", got)
	}
	// Approve redacted: irreversible, with the recipient level's rules.
	send("human", "god", "customer 2", "mail bob@corp.es", nil)
	it := Signoffs(h, false)[0]
	if err := Release(h, it.ID, Decision{Redact: true}, "me"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(h, "god"); len(got) != 4 || strings.Contains(got[3].Body, "bob@corp.es") || !strings.Contains(got[3].Body, "REDACTED") {
		t.Fatalf("redacted: %+v", got[len(got)-1])
	}
	// Reroute (with redaction by the new recipient's level: public masks everything).
	send("human", "god", "customer 3", "mail eve@corp.es", nil)
	it = Signoffs(h, false)[0]
	if err := Release(h, it.ID, Decision{Reroute: "pub", Redact: true}, "me"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(h, "pub"); len(got) != 1 || got[0].To != "pub" || strings.Contains(got[0].Body, "eve@corp.es") || len(inbox(h, "god")) != 4 {
		t.Fatalf("reroute: %+v", got)
	}
	if err := Release(h, it.ID, Decision{Reroute: "ghost"}, "me"); err == nil {
		t.Fatal("approved twice / unknown agent")
	}
	// Trigger rule by name; the human is not told (no inbox), nothing fails.
	send(hive.Trigger, "god", "ticket", "plain text", map[string]any{"source": "jira"})
	send(hive.Trigger, "god", "ticket", "plain text", map[string]any{"source": "other"})
	items = Signoffs(h, false)
	if len(items) != 1 || items[0].Source != "trigger:jira" || len(inbox(h, "god")) != 5 {
		t.Fatalf("trigger: %+v", items)
	}
	if err := Reject(h, items[0].ID, "not now", "me"); err != nil {
		t.Fatal(err)
	}
	// An agent's held mail: told, and told again on reject.
	h2, _ := withIntake(t, "from agent:conf to god")
	h2.Send(map[string]any{"to": "god", "act": "inform", "subject": "s", "body": "b"}, "conf", nil)
	if len(inbox(h2, "god")) != 0 || len(inbox(h2, "conf")) != 1 {
		t.Fatalf("agent hold: god %d conf %d", len(inbox(h2, "god")), len(inbox(h2, "conf")))
	}
	if err := Reject(h2, Signoffs(h2, false)[0].ID, "no thanks", "me"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(h2, "conf"); len(got) != 2 || !strings.Contains(got[1].Body, "no thanks") {
		t.Fatalf("reject not told: %+v", got)
	}
}

func TestIntakeAgentCannotDecideOrChange(t *testing.T) {
	h, _ := withIntake(t, "from human")
	h.Send(map[string]any{"to": "god", "subject": "s", "body": "b"}, "human", nil)
	it := Signoffs(h, false)[0]
	t.Setenv("SB_AGENT", "god")
	if err := Release(h, it.ID, Decision{}, "god"); err != ErrAgent {
		t.Fatalf("%v", err)
	}
}

func TestConnectorResultHold(t *testing.T) {
	h, p := withIntake(t, "from connector when label>=confidential")
	IntakeWait, IntakePoll = 300*time.Millisecond, 10*time.Millisecond
	defer func() { IntakeWait, IntakePoll = 50*time.Second, 250*time.Millisecond }()
	_ = p
	// An unlabelled connector is not held.
	if out, msg := HoldConnectorResult(h, "conf", "wiki", "get_page", "hello ana@corp.es"); out != "hello ana@corp.es" || msg != "" {
		t.Fatalf("%q %q", out, msg)
	}
	// crm is confidential: held, the call times out with the waiting message.
	text := "customer ana@corp.es owes Acme Corp 100"
	out, msg := HoldConnectorResult(h, "conf", "crm", "get_customer", text)
	if out != "" || !strings.Contains(msg, "waiting for the human's review: call again") {
		t.Fatalf("%q %q", out, msg)
	}
	items := Signoffs(h, false)
	if len(items) != 1 || items[0].Kind != KindConnector || items[0].Source != "connector:crm" || items[0].To != "conf" || items[0].Entities["email"] != 1 {
		t.Fatalf("%+v", items)
	}
	// Asking again does not file a second item.
	HoldConnectorResult(h, "conf", "crm", "get_customer", text)
	if len(Signoffs(h, false)) != 1 {
		t.Fatal("duplicate item")
	}
	// Approved during the wait: the call is released at once.
	done := make(chan [2]string)
	go func() {
		IntakeWait = 5 * time.Second
		o, m := HoldConnectorResult(h, "conf", "crm", "get_customer", text)
		done <- [2]string{o, m}
	}()
	time.Sleep(100 * time.Millisecond)
	if err := Release(h, items[0].ID, Decision{Redact: true}, "me"); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r[1] != "" || strings.Contains(r[0], "ana@corp.es") || !strings.Contains(r[0], "owes") {
		t.Fatalf("released: %q", r)
	}
	// The approval is kept: the retry passes with no new item.
	IntakeWait = 300 * time.Millisecond
	if o, m := HoldConnectorResult(h, "conf", "crm", "get_customer", text); o != r[0] || m != "" || len(Signoffs(h, false)) != 0 {
		t.Fatalf("retry: %q %q", o, m)
	}
	// A different result is a new question; rejecting it returns a refusal.
	HoldConnectorResult(h, "conf", "crm", "get_customer", text+" more")
	if err := Reject(h, Signoffs(h, false)[0].ID, "private", "me"); err != nil {
		t.Fatal(err)
	}
	if o, m := HoldConnectorResult(h, "conf", "crm", "get_customer", text+" more"); o != "" || !strings.Contains(m, "private") {
		t.Fatalf("reject: %q %q", o, m)
	}
	// Edited approval hands over the human's text.
	HoldConnectorResult(h, "conf", "crm", "get_customer", text+" third")
	if err := Release(h, Signoffs(h, false)[0].ID, Decision{Edit: "[summary]"}, "me"); err != nil {
		t.Fatal(err)
	}
	if o, _ := HoldConnectorResult(h, "conf", "crm", "get_customer", text+" third"); o != "[summary]" {
		t.Fatalf("edit: %q", o)
	}
}

func TestExplain(t *testing.T) {
	h, _ := withIntake(t, "from connector when label>=confidential", "from human to god when detected", "from trigger when always")
	text := "ana@corp.es pays Acme Corp with card 4111 1111 1111 1111"
	x, err := Explain(h, mustLoad(t, h), text, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]string{}
	for _, e := range x.Entities {
		types[e.Type] = e.Value
	}
	if types["email"] != "ana@corp.es" || types["customer"] != "Acme Corp" || types["card"] == "" || len(x.Levels) != 4 {
		t.Fatalf("%+v", x)
	}
	var conf, pub LevelExplain
	for _, l := range x.Levels {
		switch l.Level {
		case "confidential":
			conf = l
		case "public":
			pub = l
		}
	}
	if len(conf.Blocked) != 1 || conf.Blocked[0] != "card" || !strings.Contains(conf.Text, "«CUSTOMER_1»") && !strings.Contains(conf.Text, "CUSTOMER") {
		t.Fatalf("confidential: %+v", conf)
	}
	if pub.Text != text { // public has no gateway rules: the text is left as is
		// default action is pseudonymize for an unconfigured level
		if strings.Contains(pub.Text, "ana@corp.es") {
			t.Fatalf("public: %q", pub.Text)
		}
	}
	if conf.MailDown != MailSignoff || !strings.Contains(conf.MailLower, "blocked") {
		t.Fatalf("mail: %+v", conf)
	}
	if len(x.Rules) != 3 || x.Rules[0].Holds != "depends" || x.Rules[1].Holds != "yes" || x.Rules[2].Holds != "yes" {
		t.Fatalf("rules: %+v", x.Rules)
	}
	// One level, one agent.
	x, err = Explain(h, mustLoad(t, h), "nothing here", []string{"restricted"}, "pub")
	if err != nil || len(x.Levels) != 1 || len(x.Entities) != 0 || x.Rules[1].Holds != "no" {
		t.Fatalf("%v %+v", err, x)
	}
	if _, err := Explain(h, mustLoad(t, h), "x", []string{"nope"}, ""); err == nil {
		t.Fatal("unknown level")
	}
	// A dry run writes nothing.
	if len(Signoffs(h, true)) != 0 {
		t.Fatal("explain filed an item")
	}
}

func mustLoad(t *testing.T, h *hive.Hive) *Policy {
	p, err := Load(h)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	return p
}
