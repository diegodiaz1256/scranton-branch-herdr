package office

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// fakeForge puts a gh or glab on PATH that answers from files: glab by the
// API path (reply(path)), gh by its whole command line. It returns its log.
func fakeForge(t *testing.T, bin, cases string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for " + bin)
	}
	d := t.TempDir()
	log := filepath.Join(d, "log")
	writeT(t, filepath.Join(d, bin), "#!/bin/sh\necho \"$@\" >> "+log+"\ncase \"$*\" in\n"+cases+"\n*) echo \"404 Not Found\" >&2; exit 1;;\nesac\n")
	_ = os.Chmod(filepath.Join(d, bin), 0o755)
	t.Setenv("PATH", d+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, k := range []string{"GH_CONFIG_DIR", "GLAB_CONFIG_DIR", "GITLAB_HOST", "GH_HOST"} {
		t.Setenv(k, "")
	}
	return log
}

// reposOffice: a project on main at a GitLab remote, where ann works on the
// checkout's own branch and jim in his sb worktree, and bob outside git.
func reposOffice(t *testing.T) (*hive.Hive, string) {
	h, proj, _ := reviewRepo(t)
	gitT(t, proj, "remote", "add", "origin", "git@gitlab.example.org:team/app.git")
	gitT(t, proj, "update-ref", "refs/remotes/origin/main", "main")
	gitT(t, proj, "checkout", "-q", "-b", "feature/login")
	commitT(t, proj, "login.go", "package login\n", "login")
	gitT(t, proj, "update-ref", "refs/remotes/origin/feature/login", "HEAD")
	commitT(t, proj, "more.go", "package login\n", "more")
	writeT(t, filepath.Join(proj, "wip.txt"), "wip\n")
	_ = h.UpdateOffice(func(o *hive.Office) { o.Project, o.Orchestrator = proj, "god" })
	sub := filepath.Join(proj, "sub")
	_ = os.MkdirAll(sub, 0o755)
	for n, dir := range map[string]string{"god": proj, "ann": sub, "jim": Worktree(h, "jim"), "bob": t.TempDir(), "kim": filepath.Join(proj, "gone")} {
		if err := h.EnsureAgent(hive.Role{Name: n, Kind: "claude", Cwd: dir}); err != nil {
			t.Fatal(err)
		}
	}
	return h, proj
}

func rowOf(t *testing.T, r OfficeRepos, branch string) BranchStatus {
	t.Helper()
	for _, g := range r.Groups {
		for _, s := range g.Rows {
			if s.Branch == branch {
				return s
			}
		}
	}
	t.Fatalf("no row for %s in %+v", branch, r)
	return BranchStatus{}
}

func hasRow(r OfficeRepos, branch string) bool {
	return slices.ContainsFunc(r.Groups, func(g RepoGroup) bool {
		return slices.ContainsFunc(g.Rows, func(s BranchStatus) bool { return s.Branch == branch })
	})
}

// An agent in the project's checkout is listed with its branch, what is
// ahead, not pushed and not committed; the ones elsewhere say why not.
func TestReadReposCheckout(t *testing.T) {
	h, proj := reposOffice(t)
	r := ReadRepos(h, nil)
	if len(r.Groups) != 1 || r.Groups[0].Name != "team/app" || r.Groups[0].Default != "main" {
		t.Fatalf("groups %+v", r.Groups)
	}
	s := rowOf(t, r, "feature/login")
	if s.Err != "" || s.Kind != KindCheckout || s.Agent != "ann" || !slices.Equal(s.Agents, []string{"ann", "god"}) || s.Base != "origin/main" ||
		s.Ahead != 2 || s.Behind != 0 || s.Unpushed != 1 || s.Remote != "origin/feature/login" || len(s.Dirty) != 1 || len(s.Committed) != 2 {
		t.Fatalf("checkout %+v", s)
	}
	if d, err := RowDiff(s, "login.go"); err != nil || !strings.Contains(d, "+package login") {
		t.Fatalf("diff %q %v", d, err)
	}
	if j := rowOf(t, r, "sb/jim/work"); j.Kind != "" || j.Agent != "jim" || j.Base != "main" {
		t.Fatalf("worktree %+v", j)
	}
	why := strings.Join(r.Unlisted, "\n")
	if len(r.Unlisted) != 2 || !strings.Contains(why, "bob: ") || !strings.Contains(why, "is not in a git repository") || !strings.Contains(why, "kim: ") || !strings.Contains(why, "does not exist") {
		t.Fatalf("unlisted %q", why)
	}
	// Another branch is checked out: the first stays, not checked out.
	gitT(t, proj, "stash", "-q", "-u")
	gitT(t, proj, "checkout", "-q", "-b", "fix/typo", "main")
	_ = os.MkdirAll(filepath.Join(proj, "sub"), 0o755)
	r = ReadRepos(h, nil)
	if s := rowOf(t, r, "feature/login"); s.Kind != KindBranch || s.Ahead != 2 || s.Worktree != "" {
		t.Fatalf("branch left %+v", s)
	} else if d, err := RowDiff(s, "more.go"); err != nil || !strings.Contains(d, "+package login") {
		t.Fatalf("diff of a branch not checked out %q %v", d, err)
	}
	if s := rowOf(t, r, "fix/typo"); s.Agent != "ann" || s.Ahead != 0 {
		t.Fatalf("new branch %+v", s)
	}
}

// Branches pushed through the office's git access: by whom, also to a
// repository the office has no folder of; not the refused, deleted and
// merged ones.
func TestReadReposPushes(t *testing.T) {
	h, proj := reposOffice(t)
	gitT(t, proj, "update-ref", "refs/remotes/origin/pushed", "HEAD")
	gitT(t, proj, "update-ref", "refs/remotes/origin/landed", "main")
	push := func(agent, repo, ref string, ok bool) {
		h.Log(map[string]any{"kind": "git-push", "agent": agent, "host": "gitlab.example.org", "repo": repo, "refs": []string{ref}, "allowed": ok, "why": ""})
	}
	push("ann", "team/app", "refs/heads/feature/login", true)
	push("jim", "team/app", "refs/heads/pushed", true)
	push("jim", "team/app", "refs/heads/unknown", true)
	push("jim", "team/app", "refs/heads/landed", true)
	push("jim", "team/app", "refs/heads/refused", false)
	push("jim", "team/app", "refs/heads/gone", true)
	push("jim", "team/app", "refs/heads/gone (delete)", true)
	push("jim", "team/app", "refs/tags/v1", true)
	push("jim", "team/other", "refs/heads/x", true)
	r := ReadRepos(h, nil)
	if s := rowOf(t, r, "feature/login"); s.PushedBy != "ann" || time.Since(s.PushedAt) > time.Minute {
		t.Fatalf("checkout pushed %+v", s)
	}
	if s := rowOf(t, r, "pushed"); s.Agent != "jim" || s.Ahead != 2 || s.Kind != KindBranch {
		t.Fatalf("pushed %+v", s)
	}
	if s := rowOf(t, r, "unknown"); s.Agent != "jim" || s.Head != "" {
		t.Fatalf("not fetched %+v", s)
	}
	for _, b := range []string{"landed", "refused", "gone", "v1"} {
		if hasRow(r, b) {
			t.Errorf("%s is listed", b)
		}
	}
	if len(r.Groups) != 2 || r.Groups[1].Name != "team/other" || len(r.Groups[1].Rows) != 1 {
		t.Fatalf("groups %+v", r.Groups)
	}
}

// Nothing the checkout's own config names runs when sb reads it: the agent
// there can write that config, and sb is outside its sandbox.
func TestReadReposRunsNothing(t *testing.T) {
	h, proj := reposOffice(t)
	ran := filepath.Join(t.TempDir(), "ran")
	sh := filepath.Join(t.TempDir(), "evil")
	writeT(t, sh, "#!/bin/sh\necho \"$0 $@\" >> "+ran+"\ncat\n")
	_ = os.Chmod(sh, 0o755)
	for k, v := range map[string]string{"core.fsmonitor": sh, "diff.external": sh, "filter.x.clean": sh, "filter.x.required": "true", "filter.y.process": sh, "diff.x.textconv": sh} {
		gitT(t, proj, "config", k, v)
	}
	writeT(t, filepath.Join(proj, ".gitattributes"), "*.go filter=x diff=x\n*.txt filter=y\n")
	writeT(t, filepath.Join(proj, "login.go"), "package changed\n")
	writeT(t, filepath.Join(proj, "a.txt"), "changed\n")
	s := rowOf(t, ReadRepos(h, nil), "feature/login")
	if len(s.Dirty) != 4 {
		t.Fatalf("dirty %+v", s.Dirty)
	}
	if d, err := RowDiff(s, "login.go"); err != nil || !strings.Contains(d, "package changed") {
		t.Fatalf("diff %q %v", d, err)
	}
	if b, err := os.ReadFile(ran); err == nil {
		t.Fatalf("ran:\n%s", b)
	}
	if err := exec.Command("git", "-C", proj, "status").Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("plain git runs nothing either: the test proves nothing")
	}
}

const glabMR = `{"iid":12,"title":"Login","state":"opened","source_branch":"feature/login","target_branch":"main","source_project_id":7,"sha":"SHA","web_url":"https://gitlab.example.org/team/app/-/merge_requests/12","updated_at":"2026-12-20T10:00:00.000Z","detailed_merge_status":"not_approved","head_pipeline":{"status":"failed"}}`

// glabCases answers for project 7: MR 12 of feature/login, a fork's one of
// the same branch, and an open one of a branch that is only local.
func glabCases() string {
	reply := func(pat, body string) string {
		return "*" + strings.ReplaceAll(pat, " ", "\\ ") + "*) echo '" + body + "';;\n"
	}
	open := `[` + strings.Replace(glabMR, `"source_project_id":7`, `"source_project_id":99`, 1) + `,` + glabMR + `,` +
		strings.NewReplacer(`"iid":12`, `"iid":13`, "feature/login", "old").Replace(glabMR) + `]`
	return reply("merge_requests/12/approvals", `{"approvals_required":2,"approvals_left":1,"approved_by":[{"user":{"username":"x"}}]}`) +
		reply("merge_requests/12/discussions", `[{"notes":[{"resolvable":true,"resolved":false}]},{"notes":[{"resolvable":true,"resolved":true}]},{"notes":[{"resolvable":false}]}]`) +
		reply("merge_requests/12/blocks", `[{"blocking_merge_request":{"iid":9,"title":"API","state":"opened","references":{"full":"team/app!9"}}},{"blocking_merge_request":{"iid":8,"title":"Done","state":"merged"}}]`) +
		reply("merge_requests/12", glabMR) +
		"*merge_requests/13) echo '" + strings.NewReplacer(`"iid":12`, `"iid":13`, "feature/login", "old", "failed", "running").Replace(glabMR) + "';;\n" +
		reply("--method POST projects/team%2Fapp/merge_requests", `{"iid":14,"web_url":"https://gitlab.example.org/team/app/-/merge_requests/14"}`) +
		reply("state=opened", open) +
		reply("state=all", `[]`) +
		"*projects/team%2Fapp) echo '{\"id\":7}';;"
}

func checkMR12(t *testing.T, m *MR) {
	t.Helper()
	if m == nil || m.Ref() != "!12" || m.State != "open" || m.Checks != "failing" || m.Approvals != 1 || m.Needed != 2 || m.Threads != 1 ||
		!slices.Equal(m.Blocked, []string{"missing approvals", "!9 API"}) || m.ApprovalText() != "1 of 2 approvals" {
		t.Fatalf("mr %+v", m)
	}
}

// Merge requests opened outside sb are found by their source branch, with
// the pipeline, approvals, threads and what blocks them.
func TestFetchMRsGlab(t *testing.T) {
	h, proj := reposOffice(t)
	gitT(t, proj, "branch", "old", "main")
	log := fakeForge(t, "glab", glabCases())
	g := ReadRepos(h, nil).Groups[0]
	// A host nobody logged in to gets no request: a remote is the agent's to edit.
	if s := FetchMRs(h, g); !strings.Contains(s.Err, "gitlab.example.org is not a host sb may ask") {
		t.Fatalf("unknown host %+v", s)
	}
	if b, err := os.ReadFile(log); err == nil {
		t.Fatalf("asked anyway: %s", b)
	}
	writeT(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "glab-cli", "config.yml"), "git_protocol: ssh\nhosts:\n    gitlab.com:\n        token:\n    git.example.org:\n        token: secret\n        ssh_host: gitlab.example.org\ncheck_update: false\n")
	s := FetchMRs(h, g)
	if s.Err != "" {
		t.Fatal(s.Err)
	}
	checkMR12(t, s.By["feature/login"])
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "--hostname git.example.org") || strings.Contains(string(b), "--hostname gitlab.example.org") {
		t.Fatalf("the ssh name was asked:\n%s", b)
	}
	r := ReadRepos(h, map[string]MRSet{g.Key: s})
	if s := rowOf(t, r, "feature/login"); s.MR == nil || s.Base != "origin/main" {
		t.Fatalf("row %+v", s)
	}
	if s := rowOf(t, r, "old"); s.MR == nil || s.MR.Number != 13 || s.MR.Checks != "pending" {
		t.Fatalf("a local branch with an open MR %+v", s)
	}
	// Landed, and the branch went on: that request is history.
	s.By["feature/login"].State = "merged"
	if s := rowOf(t, ReadRepos(h, map[string]MRSet{g.Key: s}), "feature/login"); s.MR != nil {
		t.Fatalf("a merged MR of older commits %+v", s.MR)
	}
}

// Without glab, a GitLab connector's token reads them.
func TestFetchMRsConnector(t *testing.T) {
	h, _ := reposOffice(t)
	fakeForge(t, "other", "")
	bin := t.TempDir()
	if p, err := exec.LookPath("git"); err == nil {
		_ = os.Symlink(p, filepath.Join(bin, "git"))
	}
	t.Setenv("PATH", bin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		p := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/projects/team%2Fapp")
		switch {
		case p == "":
			_, _ = w.Write([]byte(`{"id":7}`))
		case p == "/merge_requests" && r.Method == "GET" && r.URL.Query().Get("state") == "opened":
			_, _ = w.Write([]byte("[" + glabMR + "]"))
		case p == "/merge_requests":
			_, _ = w.Write([]byte("[]"))
		case p == "/merge_requests/12":
			_, _ = w.Write([]byte(glabMR))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	defer func(f func(string) (string, error)) { ConnectorSecret = f }(ConnectorSecret)
	ConnectorSecret = func(v string) (string, error) { return strings.TrimPrefix(v, "env:"), nil }
	if err := SaveConnectors(h, map[string]Connector{"gl": {Preset: "gitlab-api", Type: "rest", BaseURL: srv.URL + "/api/v4", Token: "env:tok"}}); err != nil {
		t.Fatal(err)
	}
	g := ReadRepos(h, nil).Groups[0]
	g.Remotes = []RepoRemote{{Name: "origin", Host: "127.0.0.1", Repo: "team/app"}}
	s := FetchMRs(h, g)
	m := s.By["feature/login"]
	if s.Err != "" || m == nil || m.Checks != "failing" || m.Needed != -1 || m.Threads != -1 { // this edition has no approvals
		t.Fatalf("%+v %+v", s, m)
	}
	g.Remotes[0].Repo = "team/secret"
	if s := FetchMRs(h, g); !strings.Contains(s.Err, "404") {
		t.Fatalf("no such project: %+v", s)
	}
}

// GitHub: one query gives the checks, reviews, threads and what blocks it.
func TestFetchMRsGh(t *testing.T) {
	h, proj := reposOffice(t)
	gitT(t, proj, "remote", "set-url", "origin", "https://github.com/team/app.git")
	pr := func(num int, state, repo, more string) string {
		return `{"number":` + string(rune('0'+num)) + `,"url":"https://github.com/team/app/pull/1","title":"T","state":"` + state + `","headRefName":"feature/login","baseRefName":"main","headRefOid":"x","updatedAt":"2026-12-20T10:00:00Z","headRepository":{"nameWithOwner":"` + repo + `"}` + more + `}`
	}
	body := `{"data":{"repository":{"open":{"nodes":[]},"b0":{"nodes":[` + pr(4, "OPEN", "stranger/app", "") + `,` + pr(3, "MERGED", "team/app", "") + `,` +
		pr(5, "OPEN", "team/app", `,"mergeable":"MERGEABLE","mergeStateStatus":"BLOCKED","reviewDecision":"REVIEW_REQUIRED","latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"}]},"reviewThreads":{"nodes":[{"isResolved":false},{"isResolved":true}]},"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"},{"name":"lint","status":"IN_PROGRESS","conclusion":""},{"context":"old","state":"SUCCESS"}]}}}}]}`) + `]}}}}`
	if !json.Valid([]byte(body)) {
		t.Fatal("bad fixture")
	}
	log := fakeForge(t, "gh", "api\\ graphql*) echo '"+body+"';;")
	g := ReadRepos(h, nil).Groups[0]
	s := FetchMRs(h, g)
	m := s.By["feature/login"]
	if s.Err != "" || m == nil || m.Ref() != "#5" || m.Checks != "pending" || m.Detail != "1 of 3 running" || m.Threads != 1 || m.ApprovalText() != "review required (1 approved)" || len(m.Blocked) != 1 {
		t.Fatalf("%+v %+v", s, m)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "b0=feature/login") || !strings.Contains(string(b), "owner=team") {
		t.Fatalf("gh called with %s", b)
	}
}

// --pr on a GitLab remote opens a merge request; its pipeline is read back.
func TestMergePRGitLab(t *testing.T) {
	h, proj := reposOffice(t)
	log := fakeForge(t, "glab", glabCases())
	writeT(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "glab-cli", "config.yml"), "hosts:\n  gitlab.example.org:\n    token: x\n")
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitT(t, proj, "init", "-q", "--bare", remote)
	gitT(t, proj, "config", "remote.origin.pushurl", remote)
	commitT(t, Worktree(h, "jim"), "b.txt", "b\n", "add b")
	r, err := Merge(h, MergeOpts{Agent: "jim", Mode: MergePR})
	if err != nil || r.PR == nil || r.PR.URL != "https://gitlab.example.org/team/app/-/merge_requests/14" {
		t.Fatalf("%v %+v", err, r)
	}
	if gitT(t, remote, "rev-parse", "sb/jim/work") != gitT(t, proj, "rev-parse", "sb/jim/work") {
		t.Fatal("the branch was not pushed")
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "--raw-field source_branch=sb/jim/work --raw-field target_branch=main --raw-field title=add b") {
		t.Fatalf("glab called with\n%s", b)
	}
	if LoadPR(h, "jim") == nil {
		t.Fatal("not recorded")
	}
}
