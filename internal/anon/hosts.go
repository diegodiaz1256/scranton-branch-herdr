package anon

// Internal hosts and URLs: the company's own servers, named by what they
// are. A host under one of the internal domains becomes «GITLAB_HOST_1»,
// «ATLASSIAN_HOST_2»… from a table of patterns matched against the part of
// the name before the internal domain (the policy's first, then the
// defaults), so the model still knows what kind of server it is. With
// keep_path the scheme, port and path stay visible
// (https://«GITLAB_HOST_1»/group/project/-/merge_requests/92); without it a
// whole URL is one token («GITLAB_URL_1»), a bare host still a host token.

import (
	"fmt"
	"regexp"
	"strings"
)

// EntHost is the generic internal host: an action for "host" sets every kind.
const EntHost = "host"

// HostRules is the policy's description of its internal hosts.
type HostRules struct {
	// Internal: the internal domains ("corp.example" covers it and every
	// subdomain; a leading "*." or "." is the same).
	Internal []string `json:"internal_domains,omitempty"`
	// Kinds: what a host is, first match wins; then DefaultHostKinds.
	Kinds []HostKind `json:"host_kinds,omitempty"`
	// KeepPath: replace only the host of a URL, keeping its scheme, port and
	// path visible.
	KeepPath bool `json:"keep_path,omitempty"`
}

// HostKind: hosts whose name (before the internal domain) matches Match, a
// regex, are Entity ("gitlab_host": tokens «GITLAB_HOST_n»).
type HostKind struct {
	Match  string `json:"match"`
	Entity string `json:"entity"`
}

// DefaultHostKinds is the built-in table, after the policy's own.
var DefaultHostKinds = []HostKind{
	{Match: `gitlab`, Entity: "gitlab_host"},
	{Match: `github`, Entity: "github_host"},
	{Match: `git|gitea|gogs|gerrit|bitbucket|scm|svn`, Entity: "git_host"},
	{Match: `jira|confluence|atlassian|wiki`, Entity: "atlassian_host"},
	{Match: `registry|harbor|nexus|artifactory|docker|quay|npm|pypi|maven`, Entity: "registry_host"},
	{Match: `jenkins|ci|cd|build|drone|argo|argocd|tekton|teamcity|bamboo`, Entity: "ci_host"},
	{Match: `grafana|kibana|prometheus|alertmanager|monitor|monitoring|metrics|logs|elastic|splunk|sentry`, Entity: "monitoring_host"},
	{Match: `vault|keycloak|sso|auth|idp|ldap|ad`, Entity: "auth_host"},
	{Match: `db|database|postgres|pg|mysql|mariadb|mongo|redis|oracle|mssql|sql`, Entity: "db_host"},
	{Match: `k8s|kube|kubernetes|rancher|openshift|cluster`, Entity: "cluster_host"},
	{Match: `mail|smtp|imap|exchange|mx`, Entity: "mail_host"},
	{Match: `api|gw|gateway`, Entity: "api_host"},
}

type hostKind struct {
	re     *regexp.Regexp
	entity string
	match  string
}

type hostDetector struct {
	domains  []string // lowercase, no leading dot
	kinds    []hostKind
	keepPath bool
}

// hostRe: a dotted host name (at least two labels). urlRe: a URL with a
// scheme, optional user info and port, and its path, query and fragment.
var (
	hostRe = regexp.MustCompile(`(?i)[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+`)
	urlRe  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]{1,15}://(?:[^\s/?#@"'<>]*@)?([a-z0-9.-]+)(?::\d{1,5})?(?:[/?#][^\s"'<>]*)?`)
)

func newHostDetector(r HostRules) (*hostDetector, error) {
	d := &hostDetector{keepPath: r.KeepPath}
	for _, dom := range r.Internal {
		dom = strings.ToLower(strings.TrimSpace(dom))
		dom = strings.TrimPrefix(strings.TrimPrefix(dom, "*"), ".")
		if dom == "" {
			continue
		}
		if !hostRe.MatchString(dom) && !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(dom) {
			return nil, fmt.Errorf("internal domain %q is not a domain", dom)
		}
		d.domains = append(d.domains, dom)
	}
	for _, k := range append(append([]HostKind{}, r.Kinds...), DefaultHostKinds...) {
		ent := strings.ToLower(strings.TrimSpace(k.Entity))
		if !entityRe.MatchString(ent) {
			return nil, fmt.Errorf("host kind %q: bad entity %q (letters, digits and _)", k.Match, k.Entity)
		}
		re, err := regexp.Compile(`(?i)(?:^|[.\-_0-9])(?:` + k.Match + `)(?:$|[.\-_0-9])`)
		if err != nil {
			return nil, fmt.Errorf("host kind %q: %w", k.Match, err)
		}
		d.kinds = append(d.kinds, hostKind{re: re, entity: ent, match: k.Match})
	}
	return d, nil
}

// entities: every entity the detector can make (hosts and URLs).
func (d *hostDetector) entities() []string {
	out := []string{EntHost, urlEntity(EntHost)}
	for _, k := range d.kinds {
		out = append(out, k.entity, urlEntity(k.entity))
	}
	return out
}

// urlEntity: the whole-URL entity of a host entity (gitlab_host -> gitlab_url).
func urlEntity(hostEnt string) string {
	if b, ok := strings.CutSuffix(hostEnt, "_host"); ok {
		return b + "_url"
	}
	return hostEnt + "_url"
}

// internal: the internal domain host is under ("" if none).
func (d *hostDetector) internal(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, dom := range d.domains {
		if host == dom || strings.HasSuffix(host, "."+dom) {
			return dom
		}
	}
	return ""
}

// kind: the host's entity and the rule that named it.
func (d *hostDetector) kind(host, dom string) (string, string) {
	name := strings.TrimSuffix(strings.ToLower(host), dom)
	name = strings.TrimSuffix(name, ".")
	if name != "" {
		for _, k := range d.kinds {
			if k.re.MatchString(name) {
				return k.entity, "host_kinds " + k.match
			}
		}
	}
	return EntHost, "no host kind matched"
}

// detect finds the internal hosts and URLs of s.
func (d *hostDetector) detect(s string, allowed func(string) bool, off map[string]bool) []match {
	var out []match
	inURL := map[int]bool{} // host starts already covered by a URL
	if !d.keepPath {
		for _, loc := range urlRe.FindAllStringSubmatchIndex(s, -1) {
			host := s[loc[2]:loc[3]]
			dom := d.internal(host)
			if dom == "" || allowed(host) {
				continue
			}
			end := loc[1]
			for end > loc[0] && strings.ContainsRune(".,;:!)]}", rune(s[end-1])) {
				end-- // sentence punctuation after a URL is not part of it
			}
			ent, rule := d.kind(host, dom)
			ue := urlEntity(ent)
			if off[ue] {
				continue // the host alone, below, if that is on
			}
			inURL[loc[2]] = true
			out = append(out, match{start: loc[0], end: end, entity: ue, prio: 55, rule: "internal_domains " + dom + "; " + rule + " (whole URL)"})
		}
	}
	for _, loc := range hostRe.FindAllStringIndex(s, -1) {
		a, b := loc[0], loc[1]
		if inURL[a] || (a > 0 && strings.ContainsRune("@.-_", rune(s[a-1]))) || (b < len(s) && (s[b] == '-' || s[b] == '_' || s[b] == '@')) {
			continue // part of a longer name, an e-mail, or a URL already taken
		}
		host := s[a:b]
		dom := d.internal(host)
		if dom == "" || allowed(host) {
			continue
		}
		ent, rule := d.kind(host, dom)
		if off[ent] {
			continue
		}
		out = append(out, match{start: a, end: b, entity: ent, canon: strings.ToLower(host), prio: 55, rule: "internal_domains " + dom + "; " + rule})
	}
	return out
}
