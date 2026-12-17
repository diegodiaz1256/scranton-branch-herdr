package anon

import (
	"strings"
	"testing"
)

func hostSession(t *testing.T, r Rules) *Session {
	t.Helper()
	e, err := NewEngine(r)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := NewSession(e, "")
	return s
}

const hostText = "See https://gitlab.corp.example/group/project/-/merge_requests/92. " +
	"Ticket on jira.corp.example, build at ci-01.corp.example:8080, db pg-main.eu.corp.example, " +
	"app.corp.example, mail ana@corp.example, public gitlab.com and corp.example.org."

// Internal hosts become placeholders named by their kind; public ones and
// look-alikes stay; e-mails stay e-mails. Without keep_path a URL is one
// placeholder; with it, only the host. Everything comes back.
func TestInternalHosts(t *testing.T) {
	s := hostSession(t, Rules{Hosts: &HostRules{Internal: []string{"*.corp.example"}}})
	out, res := s.Anonymize(hostText)
	for _, want := range []string{"See «GITLAB_URL_1».", "on «ATLASSIAN_HOST_1»,", "at «CI_HOST_1»:8080", "db «DB_HOST_1»,", "«HOST_1», mail «EMAIL_1»", "public gitlab.com and corp.example.org."} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if res.Counts["gitlab_url"] != 1 || res.Counts["host"] != 1 {
		t.Fatalf("counts %v", res.Counts)
	}
	if back := s.Restore(out); back != hostText {
		t.Fatalf("restore: %s", back)
	}

	k := hostSession(t, Rules{Hosts: &HostRules{Internal: []string{"corp.example"}, KeepPath: true}})
	out, _ = k.Anonymize(hostText)
	if !strings.Contains(out, "https://«GITLAB_HOST_1»/group/project/-/merge_requests/92.") {
		t.Fatalf("keep path: %s", out)
	}
	if out2, _ := k.Anonymize("again GITLAB.corp.example"); out2 != "again «GITLAB_HOST_1»" {
		t.Fatalf("same host, same token: %s", out2)
	}
	if back := k.Restore(out); back != hostText {
		t.Fatalf("restore: %s", back)
	}
}

// The policy's kinds come first; "host" acts on every kind; allow keeps a
// host; Scan says which rule found each span.
func TestHostKindsAndRules(t *testing.T) {
	r := Rules{Hosts: &HostRules{Internal: []string{"corp.example"}, Kinds: []HostKind{{Match: `forge`, Entity: "gitlab_host"}, {Match: `gitlab`, Entity: "scm_host"}}},
		Actions: map[string]string{EntHost: Mask}, Allow: []string{"status.corp.example"}}
	e, err := NewEngine(r)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := NewSession(e, "")
	out, _ := s.Anonymize("forge.corp.example gitlab.corp.example status.corp.example")
	if out != "[REDACTED:gitlab_host] [REDACTED:scm_host] status.corp.example" {
		t.Fatal(out)
	}
	ents := e.Scan("x https://forge.corp.example/a and bob@x.org")
	if len(ents) != 2 || !strings.Contains(ents[0].Rule, "internal_domains corp.example; host_kinds forge") || ents[1].Rule != "built-in: e-mail" {
		t.Fatalf("%+v", ents)
	}
	for _, bad := range []Rules{
		{Hosts: &HostRules{Internal: []string{"corp.example"}, Kinds: []HostKind{{Match: `(`, Entity: "x_host"}}}},
		{Hosts: &HostRules{Internal: []string{"corp.example"}, Kinds: []HostKind{{Match: `x`, Entity: "bad entity"}}}},
		{Hosts: &HostRules{Internal: []string{"not a domain!"}}},
	} {
		if _, err := NewEngine(bad); err == nil {
			t.Fatalf("accepted %+v", bad.Hosts)
		}
	}
}

// A reserved token (a policy's example) is never given to a value, so an
// agent that writes the example gets nothing real back.
func TestReservedTokens(t *testing.T) {
	s := hostSession(t, Rules{Reserved: []string{"«EMAIL_1»", "«EMAIL_2»"}})
	out, _ := s.Anonymize("ana@corp.es")
	if out != "«EMAIL_3»" {
		t.Fatal(out)
	}
	if back := s.Restore("«EMAIL_1» and «EMAIL_3»"); back != "«EMAIL_1» and ana@corp.es" {
		t.Fatal(back)
	}
	if got := FindTokens("«PERSON_3», «MAIL-EMAIL_1», «PERSON_n», «PERSON_3»"); len(got) != 2 || got[1] != "«MAIL-EMAIL_1»" {
		t.Fatalf("%v", got)
	}
}

// New rules, same mapping: values keep their tokens.
func TestSetEngineKeepsMapping(t *testing.T) {
	s := hostSession(t, Rules{Terms: []Term{{Value: "Acme", Entity: "customer"}}})
	out, _ := s.Anonymize("Acme and Globex")
	if out != "«CUSTOMER_1» and Globex" {
		t.Fatal(out)
	}
	e2, _ := NewEngine(Rules{Terms: []Term{{Value: "Acme", Entity: "customer"}, {Value: "Globex", Entity: "customer"}}})
	s.SetEngine(e2)
	out, _ = s.Anonymize("Globex and Acme")
	if out != "«CUSTOMER_2» and «CUSTOMER_1»" {
		t.Fatal(out)
	}
}
