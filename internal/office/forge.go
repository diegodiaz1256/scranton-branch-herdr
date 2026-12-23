package office

// Merge requests (GitLab) and pull requests (GitHub) of the office's
// repositories, whoever opened them: matched by source branch, read with
// the human's own gh or glab, or with a GitLab connector's token.
//
// The host comes from the repository's remotes, which an agent working in
// the checkout can edit. So sb only talks to a host the human logged in to
// or connected (forgeHosts): a remote pointed elsewhere gets no request, and
// so no token.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// The forges sb reads.
const (
	ForgeGitHub = "github"
	ForgeGitLab = "gitlab"
)

// MR is a merge request or pull request.
type MR struct {
	Forge     string    `json:"forge"`
	Number    int       `json:"number"`
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Branch    string    `json:"branch"`
	Base      string    `json:"base"`
	Head      string    `json:"head,omitempty"` // the source branch's commit there
	State     string    `json:"state"`          // open | draft | merged | closed
	Checks    string    `json:"checks,omitempty"`
	Detail    string    `json:"detail,omitempty"`     // of the checks
	Review    string    `json:"review,omitempty"`     // approved | changes requested | review required
	Approvals int       `json:"approvals"`            // given
	Needed    int       `json:"needed"`               // approvals needed (-1: the forge does not say)
	Threads   int       `json:"threads"`              // open threads (-1: not read)
	Blocked   []string  `json:"blocked_by,omitempty"` // what keeps it from merging
	Updated   time.Time `json:"updated"`
}

// Open: it can still be merged.
func (m *MR) Open() bool { return m != nil && (m.State == "open" || m.State == "draft") }

// Ref is its short name, as its forge writes it: !12 or #12.
func (m *MR) Ref() string {
	if m.Forge == ForgeGitLab {
		return "!" + strconv.Itoa(m.Number)
	}
	return "#" + strconv.Itoa(m.Number)
}

// ApprovalText says how its review stands ("": nothing to say).
func (m *MR) ApprovalText() string {
	switch {
	case m.Needed > 0:
		return fmt.Sprintf("%d of %d approvals", m.Approvals, m.Needed)
	case m.Review != "" && m.Approvals > 0:
		return fmt.Sprintf("%s (%d approved)", m.Review, m.Approvals)
	case m.Review != "":
		return m.Review
	case m.Approvals > 0:
		return fmt.Sprintf("%d approved", m.Approvals)
	}
	return "no approvals yet"
}

// better: which of two requests of one branch to show: an open one, else
// the last touched.
func (m *MR) better(o *MR) bool {
	if o == nil || m.Open() != o.Open() {
		return o == nil || m.Open()
	}
	return m.Updated.After(o.Updated)
}

// ConnectorSecret turns a connector's stored value into the secret
// (internal/connect sets it: it imports this package).
var ConnectorSecret = func(v string) (string, error) { return "", errors.New("no connector support in this build") }

// forgeHost is a host sb may ask.
type forgeHost struct{ forge, host string }

// forgeHosts: by the host a remote names, the forge there and its web host.
// github.com and gitlab.com, the hosts gh and glab have a login for, and
// those of the office's GitLab connectors.
func forgeHosts(h *hive.Hive) map[string]forgeHost {
	out := map[string]forgeHost{
		"github.com": {ForgeGitHub, "github.com"}, "ssh.github.com": {ForgeGitHub, "github.com"},
		"gitlab.com": {ForgeGitLab, "gitlab.com"}, "altssh.gitlab.com": {ForgeGitLab, "gitlab.com"},
	}
	add := func(forge, alias, host string) {
		alias, host = strings.ToLower(strings.TrimSpace(alias)), strings.ToLower(strings.TrimSpace(host))
		if _, ok := out[alias]; alias != "" && host != "" && !ok {
			out[alias] = forgeHost{forge, host}
		}
	}
	home, _ := os.UserHomeDir()
	xdg := orDefault(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
	if b, err := os.ReadFile(filepath.Join(orDefault(os.Getenv("GH_CONFIG_DIR"), filepath.Join(xdg, "gh")), "hosts.yml")); err == nil {
		for alias, host := range yamlHosts("hosts:\n" + indentLines(string(b))) {
			add(ForgeGitHub, alias, host)
		}
	}
	add(ForgeGitHub, os.Getenv("GH_HOST"), os.Getenv("GH_HOST"))
	dirs := []string{filepath.Join(xdg, "glab-cli"), filepath.Join(home, "Library", "Application Support", "glab-cli")}
	if d := os.Getenv("GLAB_CONFIG_DIR"); d != "" {
		dirs = []string{d}
	}
	for _, d := range dirs {
		if b, err := os.ReadFile(filepath.Join(d, "config.yml")); err == nil {
			for alias, host := range yamlHosts(string(b)) {
				add(ForgeGitLab, alias, host)
			}
		}
	}
	if u := os.Getenv("GITLAB_HOST"); u != "" {
		if _, rest, ok := strings.Cut(u, "://"); ok {
			u = rest
		}
		u, _, _ = strings.Cut(u, "/")
		add(ForgeGitLab, u, u)
	}
	for _, g := range gitlabConnectors(h) {
		add(ForgeGitLab, g.host, g.host)
	}
	return out
}

func indentLines(s string) string { return "  " + strings.ReplaceAll(s, "\n", "\n  ") }

// yamlHosts reads the keys under "hosts:" of glab's (and gh's) config, and
// each one's ssh_host: the name its SSH remotes use when it is another. No
// other value is looked at (the tokens are in the same file).
func yamlHosts(s string) map[string]string {
	out := map[string]string{}
	in, indent, cur := false, 0, ""
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := len(l) - len(strings.TrimLeft(l, " "))
		k, v, ok := strings.Cut(t, ":")
		switch {
		case ind == 0:
			in, indent, cur = t == "hosts:", 0, ""
		case !in || !ok:
		case indent == 0 || ind == indent:
			indent = ind
			if cur = strings.Trim(k, `"'`); strings.TrimSpace(v) == "" {
				out[cur] = cur
			}
		case k == "ssh_host" && cur != "":
			if v = strings.Trim(strings.TrimSpace(v), `"'`); v != "" {
				out[v] = cur
			}
		}
	}
	return out
}

// gitlabConnector is a GitLab connector sb can read merge requests with.
type gitlabConnector struct{ host, base, token string }

func gitlabConnectors(h *hive.Hive) []gitlabConnector {
	cs, err := LoadConnectors(h)
	if err != nil {
		return nil
	}
	var ids []string
	for id := range cs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []gitlabConnector
	for _, id := range ids {
		c := cs[id]
		g := gitlabConnector{}
		switch c.Preset {
		case "gitlab-api":
			g.base, g.token = c.BaseURL, c.Token
		case "gitlab":
			g.base, g.token = orDefault(c.Env["GITLAB_API_URL"], "https://gitlab.com/api/v4"), c.Env["GITLAB_PERSONAL_ACCESS_TOKEN"]
		}
		u, err := url.Parse(g.base)
		if err != nil || g.token == "" || u.Hostname() == "" || u.Scheme != "https" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
			continue
		}
		g.host, g.base = strings.ToLower(u.Hostname()), strings.TrimRight(g.base, "/")
		out = append(out, g)
	}
	return out
}

// runForge runs gh or glab away from any repository, so that nothing around
// it picks the host or the project, for at most 40 seconds.
func runForge(h *hive.Hive, bin string, env []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.WaitDelay = os.TempDir(), 2*time.Second
	cmd.Env = append(append(append(os.Environ(), CAEnv(h)...), "NO_COLOR=1", "GH_PROMPT_DISABLED=1", "GLAB_NO_PROMPT=1"), env...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return out, fmt.Errorf("%s took too long", filepath.Base(bin))
	}
	if err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		return out, fmt.Errorf("%s: %s", filepath.Base(bin), hive.Clean(orDefault(msg, err.Error()), 200))
	}
	return out, nil
}

// ---- GitLab ----

// gitlabCall is one call to an instance's REST API: glab, or a connector.
type gitlabCall func(method, path string, fields map[string]string) ([]byte, error)

func glabCall(h *hive.Hive, host string) gitlabCall {
	return func(method, path string, fields map[string]string) ([]byte, error) {
		bin, err := exec.LookPath("glab")
		if err != nil {
			return nil, errors.New("glab is not installed")
		}
		args := []string{"api", "--hostname", host, "--method", method, path}
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			args = append(args, "--raw-field", k+"="+fields[k])
		}
		return runForge(h, bin, []string{"GITLAB_HOST=" + host}, args...)
	}
}

// forgeHTTP follows no redirect: it could carry the token elsewhere.
var forgeHTTP = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func connectorCall(g gitlabConnector) gitlabCall {
	token := sync.OnceValues(func() (string, error) { return ConnectorSecret(g.token) }) // may ask 1Password
	return func(method, path string, fields map[string]string) ([]byte, error) {
		tok, err := token()
		if err != nil {
			return nil, fmt.Errorf("the GitLab connector's token: %w", err)
		}
		var body io.Reader
		if fields != nil {
			b, _ := json.Marshal(fields)
			body = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, g.base+"/"+path, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(tok, "Bearer "))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := forgeHTTP.Do(req)
		if err != nil {
			return nil, errors.New(WithTLSHint("GitLab: " + err.Error()))
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return nil, err
		}
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("GitLab: %s: %s", resp.Status, hive.Clean(string(b), 200))
		}
		return b, nil
	}
}

func gitlabPath(repo string) string { return "projects/" + url.PathEscape(repo) }

// gitlabOpen finds the way in to a project: glab when it reads it, else a
// connector for that host. It returns the project's id too.
func gitlabOpen(h *hive.Hive, host, repo string) (gitlabCall, int, error) {
	var calls []gitlabCall
	if _, err := exec.LookPath("glab"); err == nil {
		calls = append(calls, glabCall(h, host))
	}
	for _, g := range gitlabConnectors(h) {
		if g.host == host {
			calls = append(calls, connectorCall(g))
		}
	}
	if len(calls) == 0 {
		return nil, 0, fmt.Errorf("no way to read %s: install glab and run glab auth login --hostname %s, or add a GitLab connector", host, host)
	}
	var first error
	for _, call := range calls {
		var p struct{ ID int }
		b, err := call("GET", gitlabPath(repo), nil)
		if err == nil {
			if err = json.Unmarshal(b, &p); err == nil && p.ID != 0 {
				return call, p.ID, nil
			}
			err = fmt.Errorf("GitLab did not describe %s", repo)
		}
		if first == nil {
			first = err
		}
	}
	return nil, 0, fmt.Errorf("%w (glab auth login --hostname %s, or a GitLab connector that can read %s)", first, host, repo)
}

type gitlabMR struct {
	IID          int    `json:"iid"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Draft        bool   `json:"draft"`
	WIP          bool   `json:"work_in_progress"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	SourceID     int    `json:"source_project_id"`
	SHA          string `json:"sha"`
	WebURL       string `json:"web_url"`
	Updated      string `json:"updated_at"`
	Conflicts    bool   `json:"has_conflicts"`
	Merge        string `json:"detailed_merge_status"`
	HeadPipeline *struct {
		Status string `json:"status"`
	} `json:"head_pipeline"`
	References struct {
		Full string `json:"full"`
	} `json:"references"`
}

func (g gitlabMR) mr() *MR {
	m := &MR{Forge: ForgeGitLab, Number: g.IID, URL: g.WebURL, Title: g.Title, Branch: g.SourceBranch, Base: g.TargetBranch, Head: g.SHA, Needed: -1, Threads: -1}
	m.Updated, _ = time.Parse(time.RFC3339, g.Updated)
	switch {
	case g.State == "merged" || g.State == "closed":
		m.State = g.State
	case g.Draft || g.WIP:
		m.State = "draft"
	default:
		m.State = "open" // opened, or locked while it merges
	}
	return m
}

// gitlabBlocks: detailed_merge_status in words. A status missing here keeps
// nothing from merging, or is said elsewhere (the pipeline, the draft).
var gitlabBlocks = map[string]string{
	"conflict": "conflicts", "need_rebase": "it needs a rebase", "discussions_not_resolved": "open threads",
	"not_approved": "missing approvals", "requested_changes": "changes requested", "ci_must_pass": "the pipeline must pass",
	"ci_still_running": "the pipeline is running", "draft_status": "draft", "merge_request_blocked": "another merge request",
	"status_checks_must_pass": "external status checks", "security_policy_violations": "security policies", "security_policy_pipeline_check": "security policies",
	"jira_association_missing": "no Jira issue in its title or description", "locked_paths": "locked paths", "locked_lfs_files": "locked LFS files",
	"title_regex": "its title does not match the project's rule", "merge_time": "it is scheduled for later", "commits_status": "its source branch has no commits",
}

// gitlabPipeline: a pipeline's status as the checks of an MR.
func gitlabPipeline(st string) (checks, detail string) {
	switch st {
	case "":
		return "none", "no pipeline"
	case "success":
		return "passing", "pipeline passed"
	case "failed", "canceled":
		return "failing", "pipeline " + st
	case "skipped":
		return "none", "pipeline skipped"
	case "manual":
		return "pending", "pipeline waits for a manual job"
	}
	return "pending", "pipeline " + strings.ReplaceAll(st, "_", " ")
}

// gitlabDetail reads what the list does not carry. What cannot be read (an
// edition without it, a token without the right) stays unknown.
func gitlabDetail(call gitlabCall, repo string, iid int) (*MR, error) {
	base := gitlabPath(repo) + "/merge_requests/" + strconv.Itoa(iid)
	b, err := call("GET", base, nil)
	if err != nil {
		return nil, err
	}
	var g gitlabMR
	if err := json.Unmarshal(b, &g); err != nil {
		return nil, errors.New("GitLab: a merge request that is not JSON")
	}
	m := g.mr()
	st := ""
	if g.HeadPipeline != nil {
		st = g.HeadPipeline.Status
	}
	m.Checks, m.Detail = gitlabPipeline(st)
	if b, err := call("GET", base+"/approvals", nil); err == nil {
		var a struct {
			Required *int              `json:"approvals_required"`
			By       []json.RawMessage `json:"approved_by"`
		}
		if json.Unmarshal(b, &a) == nil {
			m.Approvals = len(a.By)
			if a.Required != nil {
				m.Needed = *a.Required
			}
		}
	}
	for page := 1; page <= 5; page++ {
		b, err := call("GET", fmt.Sprintf("%s/discussions?per_page=100&page=%d", base, page), nil)
		var ds []struct {
			Notes []struct {
				Resolvable bool `json:"resolvable"`
				Resolved   bool `json:"resolved"`
			} `json:"notes"`
		}
		if err != nil || json.Unmarshal(b, &ds) != nil {
			break
		}
		m.Threads = max(m.Threads, 0)
		for _, d := range ds {
			for _, n := range d.Notes {
				if n.Resolvable && !n.Resolved {
					m.Threads++
					break
				}
			}
		}
		if len(ds) < 100 {
			break
		}
	}
	var deps []string
	if b, err := call("GET", base+"/blocks", nil); err == nil { // Premium; elsewhere a 404
		var bs []struct {
			By *gitlabMR `json:"blocking_merge_request"`
		}
		if json.Unmarshal(b, &bs) == nil {
			for _, x := range bs {
				if x.By != nil && x.By.State != "merged" {
					ref := "!" + strconv.Itoa(x.By.IID)
					if p, _, ok := strings.Cut(x.By.References.Full, "!"); ok && p != repo {
						ref = x.By.References.Full
					}
					deps = append(deps, ref+" "+x.By.Title)
				}
			}
		}
	}
	if why := gitlabBlocks[g.Merge]; why != "" && !(g.Merge == "merge_request_blocked" && len(deps) > 0) {
		m.Blocked = append(m.Blocked, why)
	}
	if g.Conflicts && g.Merge != "conflict" {
		m.Blocked = append(m.Blocked, "conflicts")
	}
	m.Blocked = append(m.Blocked, deps...)
	return m, nil
}

// gitlabMRs reads the project's merge requests from the wanted branches,
// and the open ones from any branch in local.
func gitlabMRs(h *hive.Hive, host, repo string, forks []string, want, local []string) (map[string]*MR, error) {
	call, id, err := gitlabOpen(h, host, repo)
	if err != nil {
		return nil, err
	}
	from := map[int]bool{id: true} // a fork's branch of the same name is another branch
	for _, f := range forks {
		if _, id, err := gitlabOpen(h, host, f); err == nil {
			from[id] = true
		}
	}
	list := func(q url.Values) ([]gitlabMR, error) {
		q.Set("order_by", "updated_at")
		b, err := call("GET", gitlabPath(repo)+"/merge_requests?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var l []gitlabMR
		if err := json.Unmarshal(b, &l); err != nil {
			return nil, errors.New("GitLab: a list of merge requests that is not JSON")
		}
		return slices.DeleteFunc(l, func(g gitlabMR) bool { return !from[g.SourceID] }), nil
	}
	open, err := list(url.Values{"state": {"opened"}, "per_page": {"100"}})
	if err != nil {
		return nil, err
	}
	out := map[string]*MR{}
	put := func(m *MR) {
		if m.better(out[m.Branch]) {
			out[m.Branch] = m
		}
	}
	for _, g := range open {
		if slices.Contains(want, g.SourceBranch) || slices.Contains(local, g.SourceBranch) {
			put(g.mr())
		}
	}
	var mu sync.Mutex
	var first error
	inParallel(want, 4, func(b string) {
		mu.Lock()
		have := out[b] != nil
		mu.Unlock()
		if have {
			return
		}
		l, err := list(url.Values{"state": {"all"}, "source_branch": {b}, "per_page": {"10"}})
		mu.Lock()
		defer mu.Unlock()
		if err != nil && first == nil {
			first = err
		}
		for _, g := range l {
			put(g.mr())
		}
	})
	inParallel(slices.Sorted(maps.Keys(out)), 4, func(b string) {
		mu.Lock()
		m := out[b]
		mu.Unlock()
		if !m.Open() {
			return
		}
		d, err := gitlabDetail(call, repo, m.Number)
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			out[b] = d
		} else if first == nil {
			first = err
		}
	})
	return out, first
}

func inParallel(xs []string, n int, f func(string)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, n)
	for _, x := range xs {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			f(x)
		}()
	}
	wg.Wait()
}

// createGitlabMR opens a merge request, or returns the open one the branch
// already has.
func createGitlabMR(h *hive.Hive, host, repo, branch, base, title, body string) (string, error) {
	call, id, err := gitlabOpen(h, host, repo)
	if err != nil {
		return "", err
	}
	var l []gitlabMR
	q := url.Values{"state": {"opened"}, "source_branch": {branch}, "per_page": {"10"}}
	if b, err := call("GET", gitlabPath(repo)+"/merge_requests?"+q.Encode(), nil); err == nil {
		_ = json.Unmarshal(b, &l)
	}
	for _, g := range l {
		if g.SourceID == id && g.SourceBranch == branch && g.TargetBranch == base {
			return g.WebURL, nil
		}
	}
	b, err := call("POST", gitlabPath(repo)+"/merge_requests", map[string]string{"source_branch": branch, "target_branch": base, "title": title, "description": body})
	if err != nil {
		return "", err
	}
	var g gitlabMR
	if json.Unmarshal(b, &g) != nil || g.WebURL == "" {
		return "", errors.New("GitLab opened no merge request: " + hive.Clean(string(b), 200))
	}
	return g.WebURL, nil
}

// ---- GitHub ----

const githubPRFields = `number url title state isDraft headRefName baseRefName headRefOid updatedAt mergeable mergeStateStatus reviewDecision
 headRepository { nameWithOwner }
 latestOpinionatedReviews(first: 50) { nodes { state } }
 reviewThreads(first: 100) { nodes { isResolved } }
 commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 100) { nodes { __typename ... on CheckRun { name status conclusion } ... on StatusContext { context state } } } } } } }`

type githubPR struct {
	Number         int       `json:"number"`
	URL            string    `json:"url"`
	Title          string    `json:"title"`
	State          string    `json:"state"`
	IsDraft        bool      `json:"isDraft"`
	HeadRefName    string    `json:"headRefName"`
	BaseRefName    string    `json:"baseRefName"`
	HeadRefOid     string    `json:"headRefOid"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Mergeable      string    `json:"mergeable"`
	MergeState     string    `json:"mergeStateStatus"`
	ReviewDecision string    `json:"reviewDecision"`
	HeadRepository *struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"headRepository"`
	Reviews struct {
		Nodes []struct{ State string } `json:"nodes"`
	} `json:"latestOpinionatedReviews"`
	Threads *struct {
		Nodes []struct {
			IsResolved bool `json:"isResolved"`
		} `json:"nodes"`
	} `json:"reviewThreads"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				Rollup *struct {
					Contexts struct {
						Nodes []struct{ Name, Status, Conclusion, Context, State string } `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (p githubPR) mr() *MR {
	m := &MR{Forge: ForgeGitHub, Number: p.Number, URL: p.URL, Title: p.Title, Branch: p.HeadRefName, Base: p.BaseRefName, Head: p.HeadRefOid, Needed: -1, Threads: -1, Updated: p.UpdatedAt}
	m.State = strings.ToLower(p.State)
	if m.State == "open" && p.IsDraft {
		m.State = "draft"
	}
	m.Review = map[string]string{"APPROVED": "approved", "CHANGES_REQUESTED": "changes requested", "REVIEW_REQUIRED": "review required"}[p.ReviewDecision]
	for _, r := range p.Reviews.Nodes {
		if r.State == "APPROVED" {
			m.Approvals++
		}
	}
	if p.Threads != nil {
		m.Threads = 0
		for _, t := range p.Threads.Nodes {
			if !t.IsResolved {
				m.Threads++
			}
		}
	}
	var checks []map[string]string // as `gh pr checks` gives them
	for _, n := range p.Commits.Nodes {
		if n.Commit.Rollup == nil {
			continue
		}
		for _, c := range n.Commit.Rollup.Contexts.Nodes {
			bucket := "pending"
			switch orDefault(c.Conclusion, c.State) {
			case "SUCCESS", "NEUTRAL", "SKIPPED":
				bucket = "pass"
			case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
				bucket = "fail"
			}
			checks = append(checks, map[string]string{"name": orDefault(c.Name, c.Context), "bucket": bucket})
		}
	}
	b, _ := json.Marshal(checks)
	m.Checks, m.Detail = summarizeChecks(b)
	switch {
	case p.Mergeable == "CONFLICTING" || p.MergeState == "DIRTY":
		m.Blocked = append(m.Blocked, "conflicts")
	case p.IsDraft:
		m.Blocked = append(m.Blocked, "draft")
	case p.MergeState == "BEHIND":
		m.Blocked = append(m.Blocked, "it is behind "+p.BaseRefName)
	case p.MergeState == "BLOCKED":
		m.Blocked = append(m.Blocked, "the branch's rules (reviews, checks or threads)")
	}
	if !m.Open() {
		m.Blocked = nil
	}
	return m
}

// githubMRs reads the repository's pull requests from the wanted branches,
// and the open ones from any branch in local, with a query or two.
func githubMRs(h *hive.Hive, host, repo string, forks []string, want, local []string) (map[string]*MR, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil, errors.New("gh is not installed: https://cli.github.com, then gh auth login --hostname " + host)
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return nil, fmt.Errorf("%s is not owner/name", repo)
	}
	from := func(p githubPR) bool {
		if p.HeadRepository == nil { // the fork is gone
			return false
		}
		n := p.HeadRepository.NameWithOwner
		return strings.EqualFold(n, repo) || slices.ContainsFunc(forks, func(f string) bool { return strings.EqualFold(n, f) })
	}
	type nodes struct{ Nodes []githubPR }
	out := map[string]*MR{}
	ask := func(branches []string, open bool) ([]githubPR, error) {
		args := []string{"api", "graphql", "--hostname", host, "-f", "owner=" + owner, "-f", "name=" + name}
		vars, sel := "$owner: String!, $name: String!", ""
		if open {
			sel = " open: pullRequests(states: OPEN, first: 100, orderBy: {field: UPDATED_AT, direction: DESC}) { nodes { headRefName headRepository { nameWithOwner } } }"
		}
		for i, b := range branches {
			vars += fmt.Sprintf(", $b%d: String!", i)
			sel += fmt.Sprintf(" b%d: pullRequests(headRefName: $b%d, first: 5, orderBy: {field: UPDATED_AT, direction: DESC}) { nodes { ...pr } }", i, i)
			args = append(args, "-f", fmt.Sprintf("b%d=%s", i, b))
		}
		q := "query(" + vars + ") { repository(owner: $owner, name: $name) {" + sel + " } }"
		if len(branches) > 0 {
			q += " fragment pr on PullRequest { " + githubPRFields + " }"
		}
		b, err := runForge(h, gh, nil, append(args, "-f", "query="+q)...)
		var r struct {
			Data struct{ Repository map[string]nodes }
		}
		if jerr := json.Unmarshal(b, &r); jerr != nil || r.Data.Repository == nil {
			if err == nil {
				err = errors.New("gh: no such repository, or not JSON")
			}
			return nil, err
		}
		for k, n := range r.Data.Repository {
			if k == "open" {
				continue
			}
			for _, p := range n.Nodes {
				if m := p.mr(); from(p) && m.better(out[m.Branch]) {
					out[m.Branch] = m
				}
			}
		}
		return r.Data.Repository["open"].Nodes, nil
	}
	open, err := ask(want, len(local) > 0)
	if err != nil {
		return nil, err
	}
	var more []string
	for _, p := range open {
		if b := p.HeadRefName; from(p) && !slices.Contains(want, b) && slices.Contains(local, b) && !slices.Contains(more, b) && len(more) < maxBranches {
			more = append(more, b)
		}
	}
	if len(more) > 0 {
		_, err = ask(more, false)
	}
	return out, err
}

// maxBranches: how many branches of a repository are asked about at once.
const maxBranches = 30

// ---- both ----

// MRSet is what one repository's forge said.
type MRSet struct {
	By  map[string]*MR // by source branch
	Err string         // why it could not be read
}

// FetchMRs reads the merge and pull requests of a repository's branches
// from each of its remotes that sb may ask (a fork's branch is proposed to
// its upstream). It takes seconds: never call it on the UI's goroutine.
func FetchMRs(h *hive.Hive, g RepoGroup) MRSet {
	s := MRSet{By: map[string]*MR{}}
	hosts := forgeHosts(h)
	var want []string
	for _, r := range g.Rows {
		if r.Branch != "" && r.Branch != g.Default && !slices.Contains(want, r.Branch) && len(want) < maxBranches {
			want = append(want, r.Branch)
		}
	}
	var asked []string
	read := false
	for _, r := range g.Remotes {
		f, ok := hosts[r.Host]
		if !ok || slices.Contains(asked, f.host+"/"+r.Repo) || len(asked) == 3 {
			continue
		}
		asked = append(asked, f.host+"/"+r.Repo)
		var forks []string
		for _, o := range g.Remotes {
			if hosts[o.Host] == f && o.Repo != r.Repo {
				forks = append(forks, o.Repo)
			}
		}
		fn := githubMRs
		if f.forge == ForgeGitLab {
			fn = gitlabMRs
		}
		got, err := fn(h, f.host, r.Repo, forks, want, g.Local)
		for b, m := range got {
			if m.better(s.By[b]) {
				s.By[b] = m
			}
		}
		read = read || err == nil
		if err != nil && s.Err == "" {
			s.Err = err.Error()
		}
	}
	switch {
	case read:
		s.Err = ""
	case len(g.Remotes) == 0:
		s.Err = "no remote: no merge requests"
	case len(asked) == 0:
		host := g.Remotes[0].Host
		s.Err = fmt.Sprintf("%s is not a host sb may ask: glab auth login --hostname %s (GitHub Enterprise: gh auth login --hostname %s), or add a GitLab connector", host, host, host)
	}
	return s
}

// FindMR is the request of one branch of the repository at dir (nil: none).
func FindMR(h *hive.Hive, dir, branch string) (*MR, error) {
	g := RepoGroup{Remotes: repoRemotes(dir), Rows: []BranchStatus{{Branch: branch}}}
	s := FetchMRs(h, g)
	if m := s.By[branch]; m != nil {
		return m, nil
	}
	if s.Err != "" {
		return nil, errors.New(s.Err)
	}
	return nil, nil
}
