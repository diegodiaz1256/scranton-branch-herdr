package office

// Hire requests and the human's review of them, like the original app's
// HireReviewQueue: an agent asks for a hire (god's hire_request tool, or a
// file in its own hires/ folder); nothing starts until the human approves
// it in Office: manage. A pending request lives in hive/.hires/, outside
// every agent's writable set, so no agent can edit or approve it. With
// auto_approve_hires (office.json) or SB_AUTO_APPROVE_HIRES, the
// orchestrator's requests start at once as before; other agents' requests
// always wait for the human. An approved hire is an ordinary hire: OS
// sandbox and tool guard included.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// HireRequest is what an agent writes to agents/<self>/hires/<name>.json.
type HireRequest struct {
	Name     string `json:"name"`
	Role     string `json:"role"`
	Goal     string `json:"goal"`
	Kind     string `json:"kind"`
	Cwd      string `json:"cwd"`
	Model    string `json:"model,omitempty"`
	Worktree bool   `json:"worktree,omitempty"` // its own git worktree (branch sb/<name>/work)
	// Access it asks for: Docker through the office (DockerRead or
	// DockerManage) and git over SSH. A request that asks for any starts by
	// itself only from the orchestrator with that God power; otherwise the
	// human sees it in the review and decides.
	Docker string `json:"docker,omitempty"`
	GitSSH bool   `json:"git_ssh,omitempty"`
	// GitWrite: with GitSSH, its project's remotes may be pushed to too
	// (GitSetRemotes), not only fetched.
	GitWrite bool `json:"git_write,omitempty"`
}

// GitMode is the git access it asks for: "", GitRead or GitWrite.
func (r HireRequest) GitMode() string {
	switch {
	case !r.GitSSH:
		return ""
	case r.GitWrite:
		return GitWrite
	}
	return GitRead
}

// AsksAccess: the request asks for Docker or git over SSH.
func (r HireRequest) AsksAccess() bool { return r.Docker != DockerOff || r.GitSSH }

// AccessText is what it asks for, for the review ("" : nothing).
func (r HireRequest) AccessText() string {
	var a []string
	if r.Docker != DockerOff {
		a = append(a, "Docker "+r.Docker)
	}
	if m := r.GitMode(); m != "" {
		a = append(a, "git over SSH ("+m+")")
	}
	return strings.Join(a, ", ")
}

// GodMayGrant: may the orchestrator's powers start this request's access
// without the human?
func GodMayGrant(p hive.GodPowers, r HireRequest) bool {
	return (r.Docker == DockerOff || p.Docker) && (!r.GitSSH || p.Git)
}

// PendingHire is a request waiting for the human (hive/.hires/<name>.json).
type PendingHire struct {
	HireRequest
	From        string `json:"from"`
	RequestedAt string `json:"requested_at"`
	// The same queue takes a temp for one job (temps.go) and the request to
	// archive an agent (archreq.go).
	Temp    *TempJob `json:"temp,omitempty"`
	Archive bool     `json:"archive,omitempty"`
}

// KindRe: a herdr agent kind as sb accepts it from a request.
var KindRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ErrNoPendingHire: no such request is waiting.
var ErrNoPendingHire = errors.New("no such hire request is waiting")

func pendingDir(h *hive.Hive) string { return filepath.Join(h.Root, ".hires") }

func pendingPath(h *hive.Hive, name string) string {
	return filepath.Join(pendingDir(h), name+".json")
}

// AutoApproveHires: may the orchestrator's requests start without review?
func AutoApproveHires(h *hive.Hive) bool {
	switch strings.ToLower(os.Getenv("SB_AUTO_APPROVE_HIRES")) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return h.Office().AutoApproveHires
}

// PendingHires lists the requests waiting for the human, oldest first.
func PendingHires(h *hive.Hive) []PendingHire {
	ents, _ := os.ReadDir(pendingDir(h))
	var out []PendingHire
	for _, e := range ents {
		n := strings.TrimSuffix(e.Name(), ".json")
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !hive.NameRe.MatchString(n) {
			continue
		}
		if p, err := loadPending(h, n); err == nil {
			out = append(out, *p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].RequestedAt != out[j].RequestedAt {
			return out[i].RequestedAt < out[j].RequestedAt
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func loadPending(h *hive.Hive, name string) (*PendingHire, error) {
	if !hive.NameRe.MatchString(name) {
		return nil, ErrNoPendingHire
	}
	b, err := os.ReadFile(pendingPath(h, name))
	if err != nil {
		return nil, ErrNoPendingHire
	}
	var p PendingHire
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	p.Name = name
	return &p, nil
}

// ProcessHires takes the hire requests agents filed. One request, one
// agent: the file is claimed (renamed) before anything else can see it
// again, then moved out (hires/.queued, .done or .failed). By default a
// request waits for the human (hive/.hires, a toast); with auto-approve
// the orchestrator's request starts at once (a live name is adopted, a
// slow start is adopted, nothing is retried). Answers go to the
// requester's inbox. Returns the agents started.
func ProcessHires(c *herdr.Client, h *hive.Hive, sbBin string) []string {
	off := h.Office()
	auto := AutoApproveHires(h) && !h.OfficePaused() // paused: nothing starts by itself
	var started []string
	for _, who := range h.Members() {
		dir := filepath.Join(h.AgentDir(who), "hires")
		ents, err := hive.ReadDirNoFollow(h.Root, dir) // never through a planted link
		if err != nil {
			continue
		}
		var names []string
		for _, e := range ents {
			// A claimed file (.claimed-x.json) is another router's work in
			// progress, not a new request (real-Claude E2E: it was hired again).
			if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, f := range names {
			src := filepath.Join(dir, f)
			claim := filepath.Join(dir, ".claimed-"+f)
			if os.Rename(src, claim) != nil {
				continue // another router took it
			}
			file := func(dest string) {
				if hive.RenameNoFollow(h.Root, claim, filepath.Join(dir, dest, f)) != nil {
					_ = os.Remove(claim)
				}
			}
			refuse := func(name, why string) {
				file(".failed")
				h.Send(map[string]any{"to": who, "act": "inform", "subject": "[hire refused] " + name, "body": why, "requires_reply": false}, "system", nil)
			}
			var req HireRequest
			b, _ := hive.ReadNoFollow(h.Root, claim)
			if err := json.Unmarshal(b, &req); err != nil {
				refuse(hive.Clean(f, 40), "The hire request is not valid JSON: "+err.Error())
				continue
			}
			if req.Name == "" {
				req.Name = strings.TrimSuffix(f, ".json")
			}
			if !hive.NameRe.MatchString(req.Name) || hive.Reserved(req.Name) {
				refuse(hive.Clean(req.Name, 40), "The name must match [a-z][a-z0-9_-]{0,31} and not be an address (human, broadcast, system, scheduler).")
				continue
			}
			if req.Kind != "" && !KindRe.MatchString(req.Kind) {
				refuse(req.Name, "Unknown engine "+hive.Clean(req.Kind, 40)+".")
				continue
			}
			if req.Cwd == "" {
				if r, err := h.Role(who); err == nil && !r.Orchestrator {
					req.Cwd = r.Cwd
				}
			} else if err := agentCwdAllowed(h, off.ProjectDirs(), req.Cwd, req.Name); err != nil {
				// An agent asks for a folder: never one that widens the sandbox
				// (the hive, home, /), and only inside the office's projects.
				refuse(req.Name, err.Error())
				continue
			}
			if req.Model == "" && (req.Kind == "" || req.Kind == "claude") && RoleDefault(h, ClassHire, "claude").Model == "" {
				req.Model = officeModel(h, "claude")
			}
			if req.Docker == "off" {
				req.Docker = DockerOff
			}
			if err := CheckDockerMode(req.Docker); err != nil {
				refuse(req.Name, err.Error())
				continue
			}
			req.GitWrite = req.GitWrite && req.GitSSH
			if who == off.Orchestrator && auto && GodMayGrant(off.Powers(), req) {
				res, err := startHire(c, h, req, sbBin)
				if err != nil {
					refuse(req.Name, err.Error())
					continue
				}
				file(".done")
				started = append(started, req.Name)
				h.Send(map[string]any{"to": who, "act": "inform", "subject": "[hired] " + req.Name, "body": hiredBody(res), "requires_reply": false}, "system", nil)
				continue
			}
			if _, err := os.Stat(pendingPath(h, req.Name)); err == nil {
				refuse(req.Name, "A hire request for "+req.Name+" is already waiting for the human.")
				continue
			}
			p := PendingHire{HireRequest: req, From: who, RequestedAt: time.Now().UTC().Format(time.RFC3339Nano)}
			_ = os.MkdirAll(pendingDir(h), 0o755)
			if err := hive.WriteJSONAtomic(pendingPath(h, req.Name), p); err != nil {
				refuse(req.Name, "Could not queue the request: "+err.Error())
				continue
			}
			file(".queued")
			h.Log(map[string]any{"kind": "hire-requested", "agent": req.Name, "from": who, "engine": req.Kind, "role": req.Role})
			if c != nil {
				_ = c.Call("notification.show", map[string]any{
					"title": "Hire request: " + avatar.For(req.Name, req.Role, req.Kind, false, IconMode(h)).Prefix() + hive.Clean(req.Name, 32) + " (" + hive.Clean(orDefault(req.Role, "agent"), 40) + ")",
					"body":  "from " + hive.Clean(who, 32) + " · prefix+d to review (Office: manage)", "sound": "request"}, nil)
			}
		}
	}
	return started
}

func startHire(c *herdr.Client, h *hive.Hive, req HireRequest, sbBin string) (*Result, error) {
	off := h.Office()
	res, err := Hire(c, h, HireOpts{Name: req.Name, Kind: req.Kind, Role: req.Role, Goal: req.Goal, Cwd: req.Cwd,
		Model: req.Model, Auto: off.Auto, Unsafe: off.AllowUnsandboxed, SbBin: sbBin, Worktree: req.Worktree,
		Docker: req.Docker, GitSSH: req.GitSSH})
	if err == nil && req.AsksAccess() {
		if m := req.GitMode(); m != "" {
			// Its project's remotes, readable or writable.
			if _, e := GitSetRemotes(h, req.Name, m); e != nil {
				h.Log(map[string]any{"kind": "git-seed-failed", "agent": req.Name, "error": e.Error()})
			}
		}
		h.Log(map[string]any{"kind": "hire-access", "agent": req.Name, "docker": req.Docker, "git": req.GitMode()})
	}
	return res, err
}

// SetHireAccess changes what a waiting request asks for (the human, in the
// review).
func SetHireAccess(h *hive.Hive, name, docker, git string) (*PendingHire, error) {
	if git != "" && git != GitRead && git != GitWrite {
		return nil, fmt.Errorf("git %q: off, read or write", hive.Clean(git, 20))
	}
	if err := CheckDockerMode(docker); err != nil {
		return nil, err
	}
	p, err := loadPending(h, name)
	if err != nil {
		return nil, err
	}
	p.Docker, p.GitSSH, p.GitWrite = docker, git != "", git == GitWrite
	return p, hive.WriteJSONAtomic(pendingPath(h, name), p)
}

func hiredBody(res *Result) string {
	body := fmt.Sprintf("%s is on the floor in pane %s (state %s, sandbox %s).", res.Name, res.Pane, res.Status, res.Sandbox)
	if res.Note != "" {
		body += " " + res.Note
	}
	return body + " Dispatch work to it with hive_send."
}

// claimPending takes a waiting request so only one decision applies.
func claimPending(h *hive.Hive, name string) (*PendingHire, string, error) {
	p, err := loadPending(h, name)
	if err != nil {
		return nil, "", err
	}
	claim := filepath.Join(pendingDir(h), ".deciding-"+name+".json")
	if err := os.Rename(pendingPath(h, name), claim); err != nil {
		return nil, "", ErrNoPendingHire
	}
	return p, claim, nil
}

func archivePending(h *hive.Hive, claim, dest, name string) {
	d := filepath.Join(pendingDir(h), dest)
	_ = os.MkdirAll(d, 0o755)
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	_ = os.Rename(claim, filepath.Join(d, name+"-"+stamp+".json"))
}

// ApproveHire starts a waiting request (the human said yes). If the start
// fails the request stays waiting, so the human can edit or reject it.
func ApproveHire(c *herdr.Client, h *hive.Hive, name, sbBin string) (*Result, error) {
	p, claim, err := claimPending(h, name)
	if err != nil {
		return nil, err
	}
	if p.Temp != nil || p.Archive {
		return approveOther(c, h, p, claim, sbBin)
	}
	res, err := startHire(c, h, p.HireRequest, sbBin)
	if err != nil {
		_ = os.Rename(claim, pendingPath(h, name))
		return nil, err
	}
	archivePending(h, claim, ".approved", name)
	h.Log(map[string]any{"kind": "hire-approved", "agent": name, "from": p.From})
	if p.From != "" {
		h.Send(map[string]any{"to": p.From, "act": "inform", "subject": "[hired] " + name, "body": "The human approved the hire. " + hiredBody(res), "requires_reply": false}, "human", nil)
	}
	return res, nil
}

// RejectHire drops a waiting request and tells the requester (act=refuse).
func RejectHire(h *hive.Hive, name, reason string) error {
	p, claim, err := claimPending(h, name)
	if err != nil {
		return err
	}
	archivePending(h, claim, ".rejected", name)
	h.Log(map[string]any{"kind": "hire-rejected", "agent": name, "from": p.From})
	subject, body := refusal(p)
	if r := strings.TrimSpace(reason); r != "" {
		body += " Reason: " + hive.Clean(r, 500)
	}
	body += " Do not ask again for the same thing; use the agents on the floor or ask the human."
	informHuman(h, p.From, "refuse", subject, body)
	return nil
}

// EditHire changes a waiting request's role, engine or folder (empty
// keeps the current value). A new engine drops the model, which belonged
// to the old one.
func EditHire(h *hive.Hive, name, role, kind, cwd string) (*PendingHire, error) {
	p, err := loadPending(h, name)
	if err != nil {
		return nil, err
	}
	if p.Archive {
		return nil, fmt.Errorf("%s: an archive request has nothing to edit: approve or reject it", name)
	}
	if role = strings.TrimSpace(role); role != "" {
		p.Role = hive.Clean(role, 200)
	}
	if kind = strings.TrimSpace(kind); kind != "" {
		if !KindRe.MatchString(kind) {
			return nil, fmt.Errorf("engine %q: use a herdr agent kind (claude, codex, gemini, opencode, pi...)", kind)
		}
		if kind != orDefault(p.Kind, "claude") {
			p.Model = ""
		}
		p.Kind = kind
	}
	if cwd = strings.TrimSpace(cwd); cwd != "" {
		abs, err := filepath.Abs(cwd)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("%s is not a folder", abs)
		}
		p.Cwd = abs
	}
	if err := hive.WriteJSONAtomic(pendingPath(h, name), p); err != nil {
		return nil, err
	}
	return p, nil
}

// IsPending: is a request for name waiting for the human?
func IsPending(h *hive.Hive, name string) bool {
	_, err := loadPending(h, name)
	return err == nil
}

// agentCwdAllowed: the folder an agent asks a new agent to work in must
// pass CheckCwd and, when the office has projects (Office.ProjectDirs),
// lie inside one of them, the hive's research/, or the folder of an agent
// already on the floor (a folder the human gave a worker).
func agentCwdAllowed(h *hive.Hive, projects []string, cwd, name string) error {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	if err := CheckCwd(h, abs, name); err != nil {
		return err
	}
	if len(projects) == 0 {
		return nil
	}
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	inside := func(dir string) bool {
		r, err := filepath.Rel(real(dir), real(abs))
		return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}
	// The hive's research/ (deliverables) is fine wherever the project is.
	if inside(filepath.Join(h.Root, "research")) {
		return nil
	}
	for _, p := range projects {
		if inside(p) {
			return nil
		}
	}
	for _, f := range workerFolders(h) {
		if inside(f) {
			return nil
		}
	}
	what := "the office project " + projects[0]
	if len(projects) > 1 {
		what = "the office projects " + strings.Join(projects, ", ")
	}
	return fmt.Errorf("cwd %s is outside %s; ask the human to add it as a project folder (Setup, or sb office project add) or to hire it there", cwd, what)
}

// workerFolders are the working folders of the office's workers (not the
// orchestrator's, not temps'): folders the human approved for one of them.
// One that is no longer a safe working folder (CheckCwd) does not count.
func workerFolders(h *hive.Hive) []string {
	god := h.Office().Orchestrator
	var out []string
	for _, n := range h.Members() {
		r, err := h.Role(n)
		if err != nil || n == god || r.Orchestrator || r.Cwd == "" || LoadTemp(h, n) != nil {
			continue
		}
		if CheckCwd(h, r.Cwd, n) == nil {
			out = append(out, r.Cwd)
		}
	}
	return out
}

// HireReviewPopup opens the hire-review popup (set by the sb binary; nil
// in tests and in processes without herdr's UI). An error such as
// herdr's ui_busy (another popup is open) means it did not open.
var HireReviewPopup func(c *herdr.Client, h *hive.Hive) error

func poppedPath(h *hive.Hive) string { return filepath.Join(pendingDir(h), ".popped") }

// PopHireReview opens the review popup once for each new waiting request:
// requests already shown in a popup do not open it again (the human
// closed it, or is in it); a popup that could not open is retried on the
// next router pass. Called after every pass.
func PopHireReview(c *herdr.Client, h *hive.Hive) bool {
	if c == nil || HireReviewPopup == nil {
		return false
	}
	pend := PendingHires(h)
	if len(pend) == 0 {
		return false
	}
	seen := map[string]bool{}
	if b, err := os.ReadFile(poppedPath(h)); err == nil {
		for _, n := range strings.Fields(string(b)) {
			seen[n] = true
		}
	}
	var names []string
	fresh := false
	for _, p := range pend {
		names = append(names, p.Name)
		fresh = fresh || !seen[p.Name]
	}
	if !fresh || HireReviewPopup(c, h) != nil {
		return false
	}
	_ = hive.WriteAtomic(poppedPath(h), []byte(strings.Join(names, "\n")+"\n"))
	return true
}
