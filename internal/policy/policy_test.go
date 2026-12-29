package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

// office makes a hive with agents under a temp SB_HOME.
func office(t *testing.T, agents ...string) *hive.Hive {
	t.Helper()
	t.Setenv("SB_HOME", t.TempDir())
	t.Setenv("SB_AGENT", "")
	root := filepath.Join(t.TempDir(), "hive")
	h, err := hive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SetOffice(hive.Office{Orchestrator: "god"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range append([]string{"god"}, agents...) {
		if err := h.EnsureAgent(hive.Role{Name: a, Kind: "claude", Cwd: t.TempDir(), Sandbox: "claude-native"}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

const yamlPolicy = `
# company AI policy
name: ACME policy
default_clearance: public
default_label: internal
levels:
  - name: public
    description: Published material
  - name: internal
    mail_down: redact
    prompt: |
      Internal only.
      Keep it in the company.
  - name: confidential
    mail_down: signoff
    gateway:
      required: true
      actions: {email: pseudonymize, iban: mask, card: block}
    egress: {deny_web: true}
  - name: restricted
    require_zero_retention: true
    providers:
      - engine: claude
        models: ["claude-*"]
        endpoint: "https://*.corp.example/*"
        zero_retention: true
      - endpoint: local
        zero_retention: true
    gateway:
      required: true
      default: pseudonymize
labels:
  paths:
    - {glob: "/srv/finance/**", level: restricted}
  connectors:
    crm: confidential
dictionary:
  customers: [Acme Corp, "Globex, Inc."]
  projects:
    - Project Falcon
`

func TestParseYAMLAndJSON(t *testing.T) {
	p, err := Parse([]byte(yamlPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Levels) != 4 || p.Levels[1].Prompt != "Internal only.\nKeep it in the company.\n" || p.Levels[2].Gateway.Actions["card"] != "block" {
		t.Fatalf("%+v", p.Levels)
	}
	if p.Dictionary.Customers[1] != "Globex, Inc." || p.Labels.Connectors["crm"] != "confidential" || !p.Levels[2].Egress.DenyWeb {
		t.Fatalf("%+v", p)
	}
	// The same as JSON.
	again, err := Parse(canonical(p))
	if err != nil || len(Diff(p, again)) != 0 {
		t.Fatalf("json round trip: %v %v", err, Diff(p, again))
	}
}

func TestValidateErrors(t *testing.T) {
	for name, src := range map[string]string{
		"one level":     "levels:\n  - name: a\n",
		"dup":           "levels:\n  - name: a\n  - name: a\n",
		"bad mail":      "levels:\n  - name: a\n  - name: b\n    mail_down: shout\n",
		"bad action":    "levels:\n  - name: a\n  - name: b\n    gateway: {actions: {email: scramble}}\n",
		"unknown label": "levels:\n  - name: a\n  - name: b\nlabels:\n  connectors: {x: zzz}\n",
		"bad regex":     "levels:\n  - name: a\n  - name: b\ndictionary:\n  regexes:\n    - {name: t, pattern: \"(\"}\n",
		"unknown field": "levels:\n  - name: a\n  - name: b\nbogus: 1\n",
		"tabs":          "levels:\n\t- name: a\n",
		"anchor":        "levels: &x\n  - name: a\n",
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSaveVersionsDiffAndAudit(t *testing.T) {
	h := office(t, "ann")
	p, _ := Parse([]byte(yamlPolicy))
	calls := 0
	AfterChange = append(AfterChange, func(*hive.Hive) { calls++ })
	defer func() { AfterChange = nil }()
	d, err := Save(h, p, "test")
	if err != nil || len(d) == 0 {
		t.Fatal(d, err)
	}
	cur, _ := Load(h)
	if cur.Version != 1 {
		t.Fatalf("v%d", cur.Version)
	}
	if d, _ := Save(h, cur, "test"); len(d) != 0 {
		t.Fatalf("no-op save changed: %v", d)
	}
	q := *cur
	q.Levels = append([]Level{}, cur.Levels...)
	q.Levels[2].Gateway.Actions = map[string]string{"email": "mask"}
	d, err = Save(h, &q, "test")
	if err != nil || len(d) == 0 || !strings.Contains(strings.Join(d, "\n"), "levels.confidential.gateway.actions") {
		t.Fatalf("%v %v", d, err)
	}
	cur, _ = Load(h)
	if cur.Version != 2 || len(History(h)) != 2 || calls != 2 {
		t.Fatalf("v%d hist %v calls %d", cur.Version, History(h), calls)
	}
	tail := strings.Join(AuditTail(h, 10), "\n")
	if !strings.Contains(tail, "policy-change") || strings.Contains(tail, "Acme") {
		t.Fatalf("audit: %s", tail)
	}
	if _, err := os.Stat(filepath.Join(h.Root, "policy")); err == nil {
		t.Fatal("policy files must not be in the hive")
	}
}

func setup(t *testing.T) (*hive.Hive, *Policy) {
	h := office(t, "pub", "conf", "rest")
	p, err := Parse([]byte(yamlPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Save(h, p, "test"); err != nil {
		t.Fatal(err)
	}
	p, _ = Load(h)
	for a, lv := range map[string]string{"conf": "confidential", "rest": "restricted", "god": "restricted"} {
		if err := SetClearance(h, p, a, lv, "test"); err != nil {
			t.Fatal(err)
		}
	}
	return h, p
}

func TestClearance(t *testing.T) {
	h, p := setup(t)
	if ClearanceOf(h, p, "pub") != "public" || ClearanceOf(h, p, "conf") != "confidential" {
		t.Fatal("clearances")
	}
	if err := SetClearance(h, p, "pub", "nope", "t"); err == nil {
		t.Fatal("unknown level accepted")
	}
	if err := SetClearance(h, p, "ghost", "public", "t"); err == nil {
		t.Fatal("unknown agent accepted")
	}
	t.Setenv("SB_AGENT", "god")
	if err := SetClearance(h, p, "pub", "restricted", "god"); err != ErrAgent {
		t.Fatalf("an agent (even god) must not set clearance: %v", err)
	}
	if ClearanceOf(h, p, "pub") != "public" {
		t.Fatal("clearance changed")
	}
}

func TestProviderRules(t *testing.T) {
	_, p := setup(t)
	local := Classify("http://localhost:11434/v1")
	corp := Classify("https://llm.corp.example/v1")
	pub := Classify("")
	if err := p.ProviderOK("restricted", "claude", "claude-sonnet-4", pub); err == nil {
		t.Fatal("public API accepted for restricted")
	}
	if err := p.ProviderOK("restricted", "claude", "claude-sonnet-4", corp); err != nil {
		t.Fatal(err)
	}
	if err := p.ProviderOK("restricted", "claude", "gpt-5", corp); err == nil {
		t.Fatal("model pattern ignored")
	}
	if err := p.ProviderOK("restricted", "codex", "llama", local); err != nil {
		t.Fatal(err)
	}
	if err := p.ProviderOK("public", "gemini", "x", pub); err != nil {
		t.Fatal(err)
	}
}

func TestCheckLaunch(t *testing.T) {
	h, p := setup(t)
	cwd := t.TempDir()
	base := LaunchInfo{Agent: "conf", Engine: "claude", Cwd: cwd, Sandbox: "claude-native"}
	// cwd unlabelled = internal: fine for confidential, not for public.
	if err := CheckLaunch(h, base); err != nil {
		t.Fatal(err)
	}
	pub := base
	pub.Agent = "pub"
	if err := CheckLaunch(h, pub); err == nil || !strings.Contains(err.Error(), "labelled internal") {
		t.Fatalf("public in an internal folder: %v", err)
	}
	nosb := base
	nosb.Sandbox = "off"
	if err := CheckLaunch(h, nosb); err == nil || !strings.Contains(err.Error(), "OS sandbox") {
		t.Fatalf("no sandbox above lowest: %v", err)
	}
	gem := base
	gem.Engine = "gemini"
	if err := CheckLaunch(h, gem); err == nil || !strings.Contains(err.Error(), "gateway") {
		t.Fatalf("unsupported engine at a gateway level: %v", err)
	}
	rest := base
	rest.Agent = "rest"
	if err := CheckLaunch(h, rest); err == nil || !strings.Contains(err.Error(), "restricted allows only") {
		t.Fatalf("restricted on the public API: %v", err)
	}
	rest.Endpoint = Classify("https://x.corp.example/api")
	rest.Model = "claude-opus-4"
	if err := CheckLaunch(h, rest); err != nil {
		t.Fatal(err)
	}
	// A folder labelled above the clearance.
	fin := t.TempDir()
	p.Labels.Paths = append(p.Labels.Paths, PathLabel{Glob: fin, Level: "restricted"})
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	c := base
	c.Cwd = filepath.Join(fin, "sub")
	if err := os.MkdirAll(c.Cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckLaunch(h, c); err == nil || !strings.Contains(err.Error(), "labelled restricted") {
		t.Fatalf("cwd in a restricted folder: %v", err)
	}
}

func TestHiddenPathsAndGlobs(t *testing.T) {
	h, p := setup(t)
	root, _ := filepath.EvalSymlinks(t.TempDir()) // macOS: under /var, a link
	for _, d := range []string{"a/finance", "b/finance", "c/open", "x"} {
		_ = os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	p.Labels.Paths = []PathLabel{{Glob: filepath.ToSlash(root) + "/*/finance/**", Level: "restricted"}, {Glob: filepath.Join(root, "x"), Level: "confidential"}}
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p, _ = Load(h)
	hidden := p.HiddenPaths("internal")
	if len(hidden) != 3 {
		t.Fatalf("hidden %v", hidden)
	}
	if got := p.HiddenPaths("confidential"); len(got) != 2 {
		t.Fatalf("confidential sees x: %v", got)
	}
	if lv := p.LevelOfPath(filepath.Join(root, "a", "finance", "q1", "f.xlsx")); lv != "restricted" {
		t.Fatalf("level %s", lv)
	}
	if lv := p.LevelOfPath(filepath.Join(root, "c", "open")); lv != "internal" {
		t.Fatalf("default label: %s", lv)
	}
	// A link to a restricted folder is that folder.
	link := filepath.Join(root, "c", "open", "lnk")
	if err := os.Symlink(filepath.Join(root, "a", "finance"), link); err == nil {
		if lv := p.LevelOfPath(link); lv != "restricted" {
			t.Fatalf("link: %s", lv)
		}
	}
	if d := DeniedFor(h, "pub"); len(d) != 3 {
		t.Fatalf("denied for pub: %v", d)
	}
	if d := DeniedFor(h, "rest"); len(d) != 0 {
		t.Fatalf("denied for rest: %v", d)
	}
}

func TestConnectorSecretRunner(t *testing.T) {
	h, p := setup(t)
	if ConnectorOK(h, "conf", "crm") != "" || ConnectorOK(h, "pub", "crm") == "" {
		t.Fatal("connector label")
	}
	if ConnectorOK(h, "pub", "other") == "" { // unlabelled = internal > public
		t.Fatal("default label")
	}
	p.Labels.Secrets = map[string]string{"DB_PASS": "restricted"}
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	if SecretOK(h, "conf", "DB_PASS") == "" || SecretOK(h, "rest", "DB_PASS") != "" {
		t.Fatal("secret label")
	}
	p, _ = Load(h)
	p.Levels[3].Egress.DenyConnectors = true
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	if ConnectorOK(h, "rest", "crm") == "" {
		t.Fatal("deny_connectors")
	}
	if !WebDenied(h, "conf") || WebDenied(h, "pub") {
		t.Fatal("deny_web")
	}
}

func inbox(h *hive.Hive, a string) []hive.Message { return h.Pending(a) }

func TestMailGate(t *testing.T) {
	h, p := setup(t)
	send := func(from, to, subj, body string) {
		h.Send(map[string]any{"to": to, "act": "inform", "subject": subj, "body": body}, from, nil)
	}
	// Same level and upward: untouched.
	send("pub", "conf", "up", "mail ana@corp.es")
	if m := inbox(h, "conf"); len(m) != 1 || !strings.Contains(m[0].Body, "ana@corp.es") {
		t.Fatalf("upward mail changed: %+v", m)
	}
	// internal -> public: redact (an internal agent).
	p.Levels[1].MailDown = MailRedact
	_ = SetClearance(h, p, "conf", "internal", "t")
	send("conf", "pub", "down", "call +34 612 345 678 or ana@corp.es about Acme Corp")
	m := inbox(h, "pub")
	if len(m) != 1 || strings.Contains(m[0].Body, "ana@corp.es") || strings.Contains(m[0].Body, "Acme") || !strings.Contains(m[0].Body, "[policy: 3") {
		t.Fatalf("redact: %+v", m)
	}
	// confidential -> public: held for the human.
	_ = SetClearance(h, p, "conf", "confidential", "t")
	send("conf", "pub", "secret plans", "iban ES9121000418450200051332 for Globex, Inc.")
	if len(inbox(h, "pub")) != 1 {
		t.Fatal("held mail was delivered")
	}
	items := Signoffs(h, false)
	if len(items) != 1 || strings.Contains(items[0].Body, "ES91") || strings.Contains(items[0].Body, "Globex") {
		t.Fatalf("queue: %+v", items)
	}
	if n := len(inbox(h, "conf")); n < 2 { // the held notice
		t.Fatalf("sender not told: %d", n)
	}
	if err := Approve(h, items[0].ID[:12], "", "human"); err != nil {
		t.Fatal(err)
	}
	if got := inbox(h, "pub"); len(got) != 2 || strings.Contains(got[1].Body, "ES91") {
		t.Fatalf("approved copy: %+v", got)
	}
	if err := Approve(h, items[0].ID, "", "human"); err == nil {
		t.Fatal("approved twice")
	}
	// reject goes back with the reason.
	send("conf", "pub", "again", "x")
	it := Signoffs(h, false)[0]
	if err := Reject(h, it.ID, "too detailed", "human"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, mm := range inbox(h, "conf") {
		if strings.Contains(mm.Body, "too detailed") {
			found = true
		}
	}
	if !found || len(inbox(h, "pub")) != 2 {
		t.Fatal("reject")
	}
	// restricted -> anyone below: blocked (default), sender told.
	send("rest", "pub", "r", "hello")
	if len(inbox(h, "pub")) != 2 {
		t.Fatal("blocked mail was delivered")
	}
	// human and god copies are not gated: to human always works.
	send("rest", "human", "report", "numbers")
	if _, err := os.Stat(filepath.Join(h.HumanDir(), "inbox")); err != nil {
		t.Fatal("human copy missing")
	}
	// a card number in a mail going down: blocked outright.
	p, _ = Load(h)
	p.Levels[2].Gateway.Actions["card"] = "block"
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	p.Levels[2].MailDown = MailRedact
	if _, err := Save(h, p, "t"); err != nil {
		t.Fatal(err)
	}
	before := len(inbox(h, "pub"))
	send("conf", "pub", "card", "4111 1111 1111 1111")
	if len(inbox(h, "pub")) != before {
		t.Fatal("blocked entity went through")
	}
	// log subject withheld
	b, _ := os.ReadFile(filepath.Join(h.Root, "log.jsonl"))
	if strings.Contains(string(b), "secret plans") {
		t.Fatal("confidential subject in the office log")
	}
}

func TestAgentCannotDecide(t *testing.T) {
	h, _ := setup(t)
	t.Setenv("SB_AGENT", "god")
	if err := Approve(h, "x", "", "god"); err != ErrAgent {
		t.Fatal(err)
	}
	if err := Reject(h, "x", "", "god"); err != ErrAgent {
		t.Fatal(err)
	}
}

func TestDeliverableLabels(t *testing.T) {
	h, p := setup(t)
	topic := filepath.Join(h.Root, "research", "q3-report")
	_ = os.MkdirAll(topic, 0o755)
	RecordDeliverable(h, "conf", filepath.Join(topic, "r.md"))
	if lv := p.DeliverableLevel(h, "q3-report"); lv != "confidential" {
		t.Fatal(lv)
	}
	RecordDeliverable(h, "pub", filepath.Join(topic, "x.md")) // never lowers
	if lv := p.DeliverableLevel(h, "q3-report"); lv != "confidential" {
		t.Fatal(lv)
	}
	if ReadableTopic(h, "pub", "q3-report") || !ReadableTopic(h, "conf", "q3-report") {
		t.Fatal("readable")
	}
	if ReadablePath(h, "pub", filepath.Join(topic, "r.md")) {
		t.Fatal("readable path")
	}
	found := false
	for _, d := range DeniedFor(h, "pub") {
		if d == topic {
			found = true
		}
	}
	if !found {
		t.Fatal("deliverable not denied")
	}
}

func TestPromptBlock(t *testing.T) {
	h, _ := setup(t)
	b := PromptBlock(h, "conf")
	for _, want := range []string{"CONFIDENTIAL", "public < internal < confidential < restricted", "AI GATEWAY", "«PERSON_n»", "pub (public)", "web search and fetch are off", "ask the human"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q in:\n%s", want, b)
		}
	}
	if strings.Contains(b, "Acme") || strings.Contains(b, "Falcon") {
		t.Fatal("dictionary leaked into the prompt")
	}
	pb := PromptBlock(h, "pub")
	if strings.Contains(pb, "AI GATEWAY") || strings.Contains(pb, "do not copy it") {
		t.Fatalf("public prompt too heavy:\n%s", pb)
	}
	h2 := office(t, "z")
	if PromptBlock(h2, "z") != "" {
		t.Fatal("no policy, no block")
	}
}

func TestMemoryFilter(t *testing.T) {
	h, _ := setup(t)
	topic := filepath.Join(h.Root, "research", "plan")
	_ = os.MkdirAll(topic, 0o755)
	RecordDeliverable(h, "rest", filepath.Join(topic, "x.md"))
	pub := MemoryFilter(h, "pub")
	rest := MemoryFilter(h, "rest")
	if pub == nil || rest == nil {
		t.Fatal("no view written")
	}
	if pub("rest", "memory.db") || !pub("pub", "memory.db") || !rest("pub", "memory.db") {
		t.Fatal("remembered items by author clearance")
	}
	if pub("", "research/plan/x.md") || !rest("", "research/plan/x.md") {
		t.Fatal("deliverable by label")
	}
	if pub("", "agents/rest/memory.md") || !pub("", "agents/pub/memory.md") {
		t.Fatal("memory.md by owner clearance")
	}
	if SeesEverything(h, "pub") || !SeesEverything(h, "rest") {
		t.Fatal("digest rule")
	}
	if MemoryFilter(office(t, "q"), "q") != nil {
		t.Fatal("no policy, no filter")
	}
}

func TestPolicyChangeNotifiesOnlyWhatChangedForThem(t *testing.T) {
	h, p := setup(t)
	// pub was started (a launch spec and its prompt on record); conf never was.
	_ = os.MkdirAll(filepath.Join(h.Root, ".launch"), 0o755)
	_ = os.WriteFile(filepath.Join(h.Root, ".launch", "pub.json"), []byte("{}"), 0o644)
	NoteStart(h, "pub", PromptBlock(h, "pub"))
	count := func(a string) int {
		n := 0
		for _, m := range h.Pending(a) {
			if strings.Contains(m.Subject, "sensitivity policy changed") {
				n++
			}
		}
		return n
	}
	before := count("pub")
	// Somebody else's clearance changes: the roster line, not pub's policy.
	_ = SetClearance(h, p, "conf", "restricted", "t")
	if count("pub") != before {
		t.Fatal("pub told about somebody else's clearance")
	}
	// Its own level's text changes: told, in full.
	q, _ := Load(h)
	q.Levels[0].Prompt = "Public means public."
	if _, err := Save(h, q, "t"); err != nil {
		t.Fatal(err)
	}
	if count("pub") != before+1 {
		t.Fatalf("pub not told: %d", count("pub"))
	}
	var body string
	for _, m := range h.Pending("pub") {
		if strings.Contains(m.Subject, "changed") {
			body = m.Body
		}
	}
	if !strings.Contains(body, "Public means public.") {
		t.Fatal(body)
	}
	if count("conf") != 0 {
		t.Fatal("an agent that never started was told")
	}
}

func TestRedactOutbound(t *testing.T) {
	h, _ := setup(t)
	in := "reach ana@corp.es about Acme Corp"
	if got := RedactOutbound(h, "pub", in); got != in {
		t.Fatalf("lowest level changed: %s", got)
	}
	if got := RedactOutbound(h, "conf", in); strings.Contains(got, "ana@") || strings.Contains(got, "Acme") {
		t.Fatalf("leak: %s", got)
	}
	if !TriggersDenied(h, "rest") && TriggersDenied(h, "pub") {
		t.Fatal("unexpected")
	}
}

func TestYAMLMultiLineFlow(t *testing.T) {
	p, err := Parse([]byte(`
levels:
  - name: a
  - name: b
    gateway:
      actions: {email: pseudonymize, phone: "mask",   # a comment, with ] and }
                iban: mask,
                card: block}
      allow: [one@x.com,
              two.com]
    providers:
      - {endpoint: "https://*.corp.example/*",
         gateway_exempt: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	g := p.Levels[1].Gateway
	if g.Actions["card"] != "block" || g.Actions["phone"] != "mask" || len(g.Allow) != 2 || g.Allow[1] != "two.com" {
		t.Fatalf("%+v", g)
	}
	if !p.Levels[1].Providers[0].GatewayExempt {
		t.Fatal("exempt lost")
	}
	if _, err := Parse([]byte("levels:\n  - name: a\n  - name: b\n    gateway: {actions: {email: mask,\n")); err == nil {
		t.Fatal("an unclosed map must fail")
	}
}

// The policy example in docs/policy.md must validate.
func TestReadmePolicyExample(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "policy.md"))
	if err != nil {
		t.Skip(err)
	}
	s := string(b)
	i := strings.Index(s, "# The policy file")
	if i < 0 {
		t.Fatal("docs/policy.md has no policy file section")
	}
	s = s[i:]
	j := strings.Index(s, "```yaml\n")
	if j < 0 {
		t.Fatal("no yaml block")
	}
	s = s[j+len("```yaml\n"):]
	s = s[:strings.Index(s, "\n```")]
	if _, err := Parse([]byte(s)); err != nil {
		t.Fatalf("README example: %v", err)
	}
}

func TestGatewayExemptRules(t *testing.T) {
	bad := `levels:
  - name: a
  - name: b
    providers: [{engine: pi, endpoint: any, gateway_exempt: true}]`
	if _, err := Parse([]byte(bad)); err == nil || !strings.Contains(err.Error(), "gateway_exempt") {
		t.Fatalf("any + gateway_exempt must be invalid: %v", err)
	}
	bad = strings.Replace(bad, "endpoint: any", "endpoint: local", 1)
	if _, err := Parse([]byte(bad)); err == nil {
		t.Fatal("local + gateway_exempt must be invalid")
	}
	p, err := Parse([]byte(`levels:
  - name: a
  - name: b
    require_zero_retention: true
    providers:
      - {engine: pi, endpoint: "https://llm.internal.example/*", gateway_exempt: true}
      - {engine: pi, models: ["big-*"], endpoint: "https://zr.example/*", gateway_exempt: true, zero_retention: true}`))
	if err != nil {
		t.Fatal(err)
	}
	in := Classify("https://llm.internal.example/v1")
	if _, ok := p.GatewayExempt("b", "pi", "x", in); ok {
		t.Fatal("zero retention is required by the level: the entry without it does not count")
	}
	if _, ok := p.GatewayExempt("b", "pi", "big-1", Classify("https://zr.example/v1")); !ok {
		t.Fatal("matching entry should exempt")
	}
	if _, ok := p.GatewayExempt("b", "pi", "small", Classify("https://zr.example/v1")); ok {
		t.Fatal("model pattern must hold")
	}
	if _, ok := p.GatewayExempt("b", "codex", "big-1", Classify("https://zr.example/v1")); ok {
		t.Fatal("engine must match")
	}
	if _, ok := p.GatewayExempt("b", "pi", "big-1", Endpoint{Kind: "default"}); ok {
		t.Fatal("the engine's public API is never exempt")
	}
}

// internal_domains, host_kinds and host_keep_path from a YAML policy reach
// the gateway's rules, and explain says which rule found each span.
func TestInternalDomainsPolicy(t *testing.T) {
	h := office(t)
	p, err := Parse([]byte(`levels:
  - name: public
  - name: secret
    gateway: {required: true}
dictionary:
  internal_domains: [corp.example]
  host_kinds:
    - {match: "forge", entity: forge_host}
  host_keep_path: true
`))
	if err != nil {
		t.Fatal(err)
	}
	x, err := Explain(h, p, "open https://forge.corp.example/g/p/-/issues/3 and jira.corp.example", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Entities) != 2 || x.Entities[0].Type != "forge_host" || !strings.Contains(x.Entities[0].Rule, "host_kinds forge") || x.Entities[1].Type != "atlassian_host" {
		t.Fatalf("%+v", x.Entities)
	}
	var sec LevelExplain
	for _, l := range x.Levels {
		if l.Level == "secret" {
			sec = l
		}
	}
	if sec.Text != "open https://«FORGE_HOST_1»/g/p/-/issues/3 and «ATLASSIAN_HOST_1»" {
		t.Fatalf("%q", sec.Text)
	}
	if _, err := Parse([]byte("levels:\n  - name: a\n  - name: b\ndictionary:\n  host_kinds:\n    - {match: \"(\", entity: x_host}\n  internal_domains: [corp.example]\n")); err == nil {
		t.Fatal("a bad host kind accepted")
	}
}
