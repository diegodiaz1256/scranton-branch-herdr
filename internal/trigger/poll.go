package trigger

// GitHub, GitLab and Linear polling, and what goes back.
//
// GitHub: `gh issue list --repo R --label L --state open` every Every
// seconds (gh's own login, or GH_TOKEN from the vault when key_secret is
// set). GitLab: `glab api projects/<path>/issues?labels=L&state=opened`
// (glab's login for the trigger's host, or GITLAB_TOKEN from the vault).
// Linear: its GraphQL API with the key from the vault. Each open
// issue with the label fires once (trigger-state.json remembers it). When
// the card it made changes status, or the agent answers the request it
// made, a comment goes back to the issue (and, for Slack, a post to the
// thread): Sweep.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/policy"
)

// GH is the gh binary (tests put a fake one on PATH).
var GH = "gh"

func ghCmd(h *hive.Hive, t Trigger, args ...string) (*exec.Cmd, error) {
	bin, err := exec.LookPath(GH)
	if err != nil {
		return nil, errors.New("gh is not installed (https://cli.github.com), or not on PATH")
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = os.Environ()
	if t.KeySecret != "" {
		tok, err := SecretValue(h, t.KeySecret)
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, "GH_TOKEN="+tok)
	}
	cmd.Env = append(cmd.Env, office.CAEnv(h)...)
	cmd.Env = append(cmd.Env, "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	return cmd, nil
}

func runGH(h *hive.Hive, t Trigger, args ...string) ([]byte, error) {
	cmd, err := ghCmd(h, t, args...)
	if err != nil {
		return nil, err
	}
	return runCLI(cmd, "gh "+args[0]+" "+args[1])
}

// runCLI runs cmd (at most a minute); a failure says what and the first
// line of its stderr.
func runCLI(cmd *exec.Cmd, what string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	go func() {
		<-ctx.Done()
		if cmd.Process != nil && ctx.Err() == context.DeadlineExceeded {
			_ = cmd.Process.Kill()
		}
	}()
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.IndexByte(msg, '\n'); i > 0 {
			msg = msg[:i]
		}
		return nil, fmt.Errorf("%s: %s", what, hive.Clean(orStr(msg, err.Error()), 200))
	}
	return out, nil
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// PollGitHub fires for the open issues with the label not fired yet.
func PollGitHub(c *herdr.Client, h *hive.Hive, t Trigger, now time.Time) (int, error) {
	out, err := runGH(h, t, "issue", "list", "--repo", t.Repo, "--label", t.Label, "--state", "open", "--limit", "50", "--json", "number,title,body,url,author,labels")
	if err != nil {
		return 0, err
	}
	var issues []map[string]any
	if err := json.Unmarshal(out, &issues); err != nil {
		return 0, errors.New("gh issue list: not JSON")
	}
	n := 0
	for _, is := range issues {
		num := toText(is["number"])
		if num == "" {
			continue
		}
		ref := "github:" + t.Repo + "#" + num
		if _, seen := LoadState(h).Seen[t.ID+"|"+ref]; seen {
			continue
		}
		is["repo"] = t.Repo
		ev := Event{Title: t.Repo + "#" + num + ": " + toText(is["title"]), Fields: is, Source: "github " + t.Repo + "#" + num, Ref: ref}
		if _, err := FireAndRecord(c, h, t, ev, now); err == nil {
			n++
		}
	}
	return n, nil
}

// GLab is the glab binary (tests put a fake one on PATH).
var GLab = "glab"

// glabCmd runs glab against the trigger's instance: glab's own login for
// that host, or GITLAB_TOKEN from the vault when key_secret is set. It
// runs in the temp folder so that no git repository around it picks the
// host or the project.
func glabCmd(h *hive.Hive, t Trigger, args ...string) (*exec.Cmd, error) {
	bin, err := exec.LookPath(GLab)
	if err != nil {
		return nil, errors.New("glab is not installed (https://gitlab.com/gitlab-org/cli), or not on PATH")
	}
	host, err := GitLabHost(t.Host)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GITLAB_HOST="+host)
	if t.KeySecret != "" {
		tok, err := SecretValue(h, t.KeySecret)
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, "GITLAB_TOKEN="+tok)
	}
	// No NO_PROMPT: new glabs warn on it, and the warning would hide the
	// error. Without a terminal (stdin is /dev/null) glab never prompts.
	cmd.Env = append(cmd.Env, office.CAEnv(h)...)
	cmd.Env = append(cmd.Env, "GLAB_NO_PROMPT=1", "NO_COLOR=1")
	return cmd, nil
}

// glabAPI calls GitLab's REST API (v4) through `glab api`: it works the
// same in every glab version, old ones without --output json included.
func glabAPI(h *hive.Hive, t Trigger, args ...string) ([]byte, error) {
	host, err := GitLabHost(t.Host)
	if err != nil {
		return nil, err
	}
	cmd, err := glabCmd(h, t, append([]string{"api", "--hostname", host}, args...)...)
	if err != nil {
		return nil, err
	}
	return runCLI(cmd, "glab api")
}

// gitlabProject is the API's id for a project path (group/sub/name).
func gitlabProject(repo string) string { return url.PathEscape(repo) }

// PollGitLab fires for the open issues with the label not fired yet.
func PollGitLab(c *herdr.Client, h *hive.Hive, t Trigger, now time.Time) (int, error) {
	q := url.Values{"state": {"opened"}, "labels": {t.Label}, "per_page": {"50"}, "order_by": {"created_at"}, "sort": {"asc"}}
	out, err := glabAPI(h, t, "projects/"+gitlabProject(t.Repo)+"/issues?"+q.Encode())
	if err != nil {
		return 0, err
	}
	var issues []map[string]any
	if err := json.Unmarshal(out, &issues); err != nil {
		return 0, errors.New("glab api issues: not JSON")
	}
	n := 0
	for _, is := range issues {
		iid := toText(is["iid"])
		if iid == "" {
			continue
		}
		ref := "gitlab:" + t.Repo + "#" + iid
		if _, seen := LoadState(h).Seen[t.ID+"|"+ref]; seen {
			continue
		}
		is["repo"] = t.Repo
		ev := Event{Title: t.Repo + "#" + iid + ": " + toText(is["title"]), Fields: is, Source: "gitlab " + t.Repo + "#" + iid, Ref: ref}
		if _, err := FireAndRecord(c, h, t, ev, now); err == nil {
			n++
		}
	}
	return n, nil
}

// LinearURL is Linear's GraphQL endpoint (tests point it elsewhere).
var LinearURL = "https://api.linear.app/graphql"

func linearCall(key, query string, vars map[string]any) (map[string]any, error) {
	b, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, err := http.NewRequest(http.MethodPost, LinearURL, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, errors.New("linear: " + scrub(err.Error(), key))
	}
	defer resp.Body.Close()
	var out struct {
		Data   map[string]any `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("linear: %s", resp.Status)
	}
	if len(out.Errors) > 0 {
		return nil, errors.New("linear: " + hive.Clean(out.Errors[0].Message, 160))
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("linear: %s", resp.Status)
	}
	return out.Data, nil
}

const linearIssues = `query($label: String!, $team: String) {
  issues(first: 50, filter: {labels: {name: {eqIgnoreCase: $label}}, state: {type: {nin: ["completed", "canceled"]}}, team: {key: {eq: $team}}}) {
    nodes { id identifier title description url }
  }
}`

const linearIssuesAnyTeam = `query($label: String!) {
  issues(first: 50, filter: {labels: {name: {eqIgnoreCase: $label}}, state: {type: {nin: ["completed", "canceled"]}}}) {
    nodes { id identifier title description url }
  }
}`

// PollLinear fires for the open issues with the label not fired yet.
func PollLinear(c *herdr.Client, h *hive.Hive, t Trigger, now time.Time) (int, error) {
	key, err := SecretValue(h, t.KeySecret)
	if err != nil {
		return 0, err
	}
	q, vars := linearIssuesAnyTeam, map[string]any{"label": t.Label}
	if t.Team != "" {
		q, vars["team"] = linearIssues, t.Team
	}
	data, err := linearCall(key, q, vars)
	if err != nil {
		return 0, err
	}
	issues, _ := Lookup(data, "issues.nodes")
	list, _ := issues.([]any)
	n := 0
	for _, x := range list {
		is, _ := x.(map[string]any)
		id := toText(is["id"])
		if id == "" {
			continue
		}
		ref := "linear:" + id
		if _, seen := LoadState(h).Seen[t.ID+"|"+ref]; seen {
			continue
		}
		ev := Event{Title: toText(is["identifier"]) + ": " + toText(is["title"]), Fields: is, Source: "linear " + toText(is["identifier"]), Ref: ref}
		if _, err := FireAndRecord(c, h, t, ev, now); err == nil {
			n++
		}
	}
	return n, nil
}

// ---- back to where it came from ----

// CommentGitHub comments on the issue of ref ("github:o/r#12").
var CommentGitHub = func(h *hive.Hive, t Trigger, ref, text string) error {
	rest, ok := strings.CutPrefix(ref, "github:")
	repo, num, ok2 := strings.Cut(rest, "#")
	if !ok || !ok2 {
		return errors.New("not a GitHub issue")
	}
	_, err := runGH(h, t, "issue", "comment", num, "--repo", repo, "--body", text)
	return err
}

// CommentGitLab comments (a note) on the issue of ref ("gitlab:g/r#12").
var CommentGitLab = func(h *hive.Hive, t Trigger, ref, text string) error {
	rest, ok := strings.CutPrefix(ref, "gitlab:")
	i := strings.LastIndexByte(rest, '#')
	if !ok || i <= 0 {
		return errors.New("not a GitLab issue")
	}
	repo, iid := rest[:i], rest[i+1:]
	_, err := glabAPI(h, t, "--method", "POST", "projects/"+gitlabProject(repo)+"/issues/"+url.PathEscape(iid)+"/notes", "--raw-field", "body="+text)
	return err
}

// CommentLinear comments on the issue of ref ("linear:<id>").
var CommentLinear = func(h *hive.Hive, t Trigger, ref, text string) error {
	id, ok := strings.CutPrefix(ref, "linear:")
	if !ok {
		return errors.New("not a Linear issue")
	}
	key, err := SecretValue(h, t.KeySecret)
	if err != nil {
		return err
	}
	_, err = linearCall(key, `mutation($id: String!, $body: String!) { commentCreate(input: {issueId: $id, body: $body}) { success } }`, map[string]any{"id": id, "body": text})
	return err
}

// sentReplies: what agent sent in conversation conv since t (outbox/.sent).
func sentReplies(h *hive.Hive, agent, conv string, since time.Time) []hive.Message {
	if agent == "" || conv == "" || !hive.NameRe.MatchString(agent) {
		return nil
	}
	dir := filepath.Join(h.AgentDir(agent), "outbox", ".sent")
	ents, _ := hive.ReadDirNoFollow(h.Root, dir)
	var out []hive.Message
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), "bad-") {
			continue
		}
		b, err := hive.ReadNoFollow(h.Root, filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m hive.Message
		if json.Unmarshal(b, &m) != nil || m.Conversation != conv {
			continue
		}
		if at, err := time.Parse(time.RFC3339Nano, m.CreatedAt); err != nil || at.Before(since.Truncate(time.Second)) {
			continue
		}
		out = append(out, m)
	}
	sortByCreated(out)
	return out
}

func sortByCreated(l []hive.Message) {
	for i := 1; i < len(l); i++ {
		for j := i; j > 0 && l[j].CreatedAt < l[j-1].CreatedAt; j-- {
			l[j], l[j-1] = l[j-1], l[j]
		}
	}
}

// Sweep sends back what happened since the last sweep: replies to the
// requests a trigger made, and status changes of the cards it made.
// slack gives a trigger's Slack client.
func Sweep(h *hive.Hive, now time.Time, slack func(Trigger) (SlackAPI, error)) {
	f := Load(h)
	st := LoadState(h)
	if len(st.Fired) == 0 {
		return
	}
	statuses := map[string]hive.Task{}
	if tasks, err := h.Tasks(); err == nil {
		for _, t := range tasks {
			statuses[t.ID] = t
		}
	}
	type update struct {
		i      int
		text   string
		posted string // a reply's id
		status string
	}
	var ups []update
	for i, fd := range st.Fired {
		if fd.Card != "" {
			if c, ok := statuses[fd.Card]; ok && c.Status != fd.Status {
				who := ""
				if c.Assignee != "" {
					who = " (" + c.Assignee + ")"
				}
				ups = append(ups, update{i: i, status: c.Status, text: "Scranton Branch: task " + fd.Card + " is now " + c.Status + who + "."})
			}
		}
		for _, m := range sentReplies(h, fd.Agent, fd.Conv, fd.At) {
			if m.From != fd.Agent || containsStr(fd.Posted, m.ID) {
				continue
			}
			ups = append(ups, update{i: i, posted: m.ID, text: fd.Agent + " (" + m.Act + "): " + strings.TrimSpace(hive.Clean(m.Subject, 200)) + "\n\n" + clip(m.Body, 3000)})
		}
	}
	if len(ups) == 0 {
		return
	}
	apis := map[string]SlackAPI{}
	sent := map[int][]update{}
	for _, u := range ups {
		fd := st.Fired[u.i]
		t, err := f.Find(fd.ID)
		if err != nil {
			sent[u.i] = append(sent[u.i], u) // the trigger is gone: nothing to tell
			continue
		}
		if u.posted != "" {
			// An agent's words going to Slack, GitHub, GitLab or Linear leave the office:
			// sensitivity zones may forbid it, or take the sensitive values out.
			if policy.TriggersDenied(h, fd.Agent) {
				Record(h, Entry{At: now, ID: t.ID, Kind: t.Kind, Source: fd.Ref, Result: "reply of " + fd.Agent + " withheld: its sensitivity level may not post outside"})
				sent[u.i] = append(sent[u.i], u)
				continue
			}
			u.text = policy.RedactOutbound(h, fd.Agent, u.text)
		}
		switch fd.Kind {
		case KindSlack:
			api, ok := apis[t.ID]
			if !ok {
				if api, err = slack(*t); err != nil {
					continue
				}
				apis[t.ID] = api
			}
			err = api.Post(fd.Channel, fd.Thread, u.text)
		case KindGitHub:
			err = CommentGitHub(h, *t, fd.Ref, u.text)
		case KindGitLab:
			err = CommentGitLab(h, *t, fd.Ref, u.text)
		case KindLinear:
			err = CommentLinear(h, *t, fd.Ref, u.text)
		}
		if err != nil {
			Record(h, Entry{At: now, ID: t.ID, Kind: t.Kind, Source: fd.Ref, Result: "update not sent back: " + err.Error()})
			continue
		}
		sent[u.i] = append(sent[u.i], u)
	}
	EditState(h, now, func(s *State) {
		for i, us := range sent {
			old := st.Fired[i]
			for j := range s.Fired {
				x := &s.Fired[j]
				if x.ID != old.ID || x.Ref != old.Ref || !x.At.Equal(old.At) {
					continue
				}
				for _, u := range us {
					if u.status != "" {
						x.Status = u.status
					}
					if u.posted != "" && !containsStr(x.Posted, u.posted) {
						x.Posted = append(x.Posted, u.posted)
					}
				}
			}
		}
	})
}
