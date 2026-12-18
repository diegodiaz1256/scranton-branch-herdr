package office

// Temps: agents hired for one job. Ported from the original app's
// agentTemps.ts, tempWorkers.ts, workerCap.ts and the worker tick of
// index.ts. A temp is an ordinary sandboxed hire plus a record in
// hive/control/temps/ (no agent can write there) that says whose it is. It
// gets its job by mail from whoever asked for it; its done goes back there,
// and the office archives it: pane closed, folder moved to archive/ with
// its mail, its worktree and branch kept.
//
// Who may start one: the human (sb temp hire), a schedule, the
// orchestrator, and any agent the human gave a quota. An agent's request
// waits for the human's review like every hire (hires.go); only the
// orchestrator's start at once, and only with auto-approve on.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/cost"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// TempJob is what a temp is asked to do (agents/<id>/spawn-requests/*.json,
// the original's fields).
type TempJob struct {
	ID        string `json:"id,omitempty"`
	Objective string `json:"objective"`
	Name      string `json:"name,omitempty"` // title of the job
	Cwd       string `json:"cwd,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Provider  string `json:"provider,omitempty"` // the original app's name for kind
	Model     string `json:"model,omitempty"`
	Isolate   *bool  `json:"isolate,omitempty"` // own git worktree (default yes, in a repository)
	TokenCap  int64  `json:"tokenCap,omitempty"`
	CloneOf   string `json:"-"` // a copy of this agent: never from an agent's file
}

// Temp is hive/control/temps/<name>.json.
type Temp struct {
	Name      string    `json:"name"`
	Title     string    `json:"title"`
	Objective string    `json:"objective"`
	HiredBy   string    `json:"hired_by"` // human | orchestrator | agent | schedule
	Boss      string    `json:"boss"`     // who gets its done
	CloneOf   string    `json:"clone_of,omitempty"`
	TokenCap  int64     `json:"token_cap,omitempty"`
	SpawnedAt time.Time `json:"spawned_at"`
	Starting  bool      `json:"starting,omitempty"`
	Order     string    `json:"order,omitempty"` // the work order's message id
	CapWarned bool      `json:"cap_warned,omitempty"`
	IdleSince time.Time `json:"idle_since,omitempty"`
	SeenAt    time.Time `json:"seen_at,omitempty"`
	// Work tokens: today's ledger figure, and the days before it.
	WorkDay  string `json:"work_day,omitempty"`
	WorkSeen int64  `json:"work_seen,omitempty"`
	WorkPast int64  `json:"work_past,omitempty"`
}

const (
	capWarnAt       = 0.8              // workerCap.ts CAP_WARN_AT
	tempStartMax    = 10 * time.Minute // a reservation older than this died with its starter
	tempDoneGrace   = 2 * time.Minute  // a temp that reported done and still works
	tempStartWait   = 20 * time.Second
	maxObjective    = 8000
	tempSweepGapMax = 5 * time.Minute // the office was not watched: idle time starts again
)

func tempsDir(h *hive.Hive) string { return filepath.Join(h.Root, "control", "temps") }

func tempPath(h *hive.Hive, name string) string { return filepath.Join(tempsDir(h), name+".json") }

// LoadTemp is name's record, nil when it is not a temp.
func LoadTemp(h *hive.Hive, name string) *Temp {
	if !hive.NameRe.MatchString(name) {
		return nil
	}
	b, err := hive.ReadNoFollow(h.Root, tempPath(h, name))
	if err != nil {
		return nil
	}
	var t Temp
	if json.Unmarshal(b, &t) != nil {
		return nil
	}
	t.Name = name
	return &t
}

func saveTemp(h *hive.Hive, t *Temp) error {
	return hive.WriteNoFollow(h.Root, tempPath(h, t.Name), mustJSON(t), 0o644)
}

// Temps lists the running temps, oldest first. Each one holds a desk.
func Temps(h *hive.Hive) []Temp {
	ents, _ := hive.ReadDirNoFollow(h.Root, tempsDir(h))
	var out []Temp
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			if t := LoadTemp(h, n); t != nil {
				out = append(out, *t)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SpawnedAt.Before(out[j].SpawnedAt) })
	return out
}

// tempProblem is why who may not ask for a temp, "" when it may
// (agentTemps.ts agentTempProblem).
func tempProblem(h *hive.Hive, who string) string {
	off := h.Office()
	if LoadTemp(h, who) != nil {
		return "a temp cannot start temps of its own: send what you need to whoever started you"
	}
	if who == off.Orchestrator {
		return ""
	}
	quota := off.QuotaOf(who)
	if quota <= 0 {
		return "the human has not allowed you to start temps (sb temp quota " + who + " 1). Ask god or the human, or do the work yourself"
	}
	mine := 0
	for _, t := range Temps(h) {
		if t.HiredBy == "agent" && t.Boss == who {
			mine++
		}
	}
	for _, p := range PendingHires(h) {
		if p.Temp != nil && p.From == who {
			mine++
		}
	}
	if mine >= quota {
		return fmt.Sprintf("you already have %d temp(s) running or waiting for review and your limit is %d at once. Wait for one to send its done, or archive one you no longer need", mine, quota)
	}
	return ""
}

// ErrNoDesk: the office runs as many temps as the human allows.
var ErrNoDesk = errors.New("every temp desk in the office is taken")

func deskFree(h *hive.Hive) bool { return len(Temps(h)) < h.Office().TempsAtOnce() }

// tempName picks a name nobody has or had: worker-<id>, or
// worker-<agent>-<id> for an agent's own temp.
func tempName(h *hive.Hive, owner, id string) string {
	base := "worker-"
	if owner != "" {
		base += slug(owner, 10) + "-"
	}
	base += orDefault(slug(id, 32), "job")
	base = strings.Trim(base[:min(len(base), 28)], "-")
	taken := func(n string) bool {
		return fileExists(h.AgentDir(n)) || LoadTemp(h, n) != nil || IsPending(h, n) || Worktree(h, n) != "" || fileExists(cost.StatePath(h, n))
	}
	name := base
	for i := 2; taken(name); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// checkJob validates and completes a job. owner: the agent that asked ("":
// the human, the orchestrator or a schedule).
func checkJob(h *hive.Hive, job *TempJob, owner string) error {
	job.Objective = strings.TrimSpace(job.Objective)
	if job.Objective == "" {
		return errors.New(`"objective" is required: the whole job, self-contained`)
	}
	if len([]rune(job.Objective)) > maxObjective {
		return fmt.Errorf("the objective is over %d characters: put the details in a file under research/ and give its path", maxObjective)
	}
	job.Name = hive.Clean(orDefault(job.Name, firstWords(job.Objective, 60)), 60)
	job.Kind = orDefault(job.Kind, job.Provider)
	if job.Kind != "" && !KindRe.MatchString(job.Kind) {
		return fmt.Errorf("unknown engine %s", hive.Clean(job.Kind, 40))
	}
	job.TokenCap = max(job.TokenCap, 0)
	off := h.Office()
	from := owner
	if job.CloneOf != "" {
		from = job.CloneOf
		r, err := h.Role(from)
		switch {
		case err != nil:
			return fmt.Errorf("%s is no longer in the office", from)
		case from == off.Orchestrator || r.Orchestrator:
			return errors.New("the orchestrator cannot be cloned into a temp")
		case LoadTemp(h, from) != nil:
			return errors.New("a temp cannot be cloned")
		}
		job.Kind, job.Model, job.Cwd = r.Kind, "", ""
	}
	if from != "" {
		r, err := h.Role(from)
		if err != nil {
			return fmt.Errorf("there is no agent %q", from)
		}
		job.Kind = orDefault(job.Kind, r.Kind)
		if s, err := LoadSpec(h, from); err == nil && job.Model == "" && job.Kind == r.Kind {
			job.Model = s.Opts.Model
		}
		own := within(h.AgentDir(from), r.Cwd) // it works in its own hive folder: a temp cannot
		switch {
		case job.Cwd == "" && !own:
			job.Cwd = r.Cwd
		case job.Cwd != "" && !within(r.Cwd, job.Cwd):
			return fmt.Errorf("%s is outside your working folder (%s): a temp of yours stays inside it", job.Cwd, r.Cwd)
		}
	}
	job.Kind = orDefault(job.Kind, "claude")
	if job.Model == "" && job.Kind == "claude" && RoleDefault(h, ClassTemp, "claude").Model == "" {
		job.Model = officeModel(h, "claude")
	}
	if job.Cwd != "" && from == "" {
		return agentCwdAllowed(h, off.ProjectDirs(), job.Cwd, "worker")
	}
	return nil
}

func firstWords(s string, n int) string {
	s, _, _ = strings.Cut(s, "\n")
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
		if i := strings.LastIndexByte(s, ' '); i > n/2 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s)
}

// within: is p dir or inside it (links resolved)?
func within(dir, p string) bool {
	if dir == "" || p == "" {
		return false
	}
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	r, err := filepath.Rel(real(dir), real(p))
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// hireTemp is Hire, a variable for tests.
var hireTemp = Hire

// StartTemp hires one temp for job and mails it the work. by is human,
// orchestrator, agent or schedule; owner the agent that asked (by "agent").
// name "" picks one.
func StartTemp(c *herdr.Client, h *hive.Hive, name string, job TempJob, by, owner, sbBin string) (*Result, error) {
	if err := checkJob(h, &job, owner); err != nil {
		return nil, err
	}
	off := h.Office()
	boss := off.Orchestrator
	switch by {
	case "agent":
		boss = owner
	case "human":
		boss = "human"
	}
	t := &Temp{Title: job.Name, Objective: job.Objective, HiredBy: by, Boss: boss, CloneOf: job.CloneOf, TokenCap: job.TokenCap, SpawnedAt: time.Now().UTC(), Starting: true}
	if t.TokenCap == 0 {
		t.TokenCap = off.TempTokenCap
	}
	// Take the desk first: two starts at once never pass the cap together.
	err := func() error {
		defer h.Lock("temps")()
		if !deskFree(h) {
			return fmt.Errorf("%w (%d of %d at once; sb temp max changes it). Try again once one finishes", ErrNoDesk, len(Temps(h)), off.TempsAtOnce())
		}
		if name == "" {
			name = tempName(h, owner, orDefault(job.ID, job.Name))
		} else if _, err := h.Role(name); err == nil || LoadTemp(h, name) != nil {
			return fmt.Errorf("%s is already running", name)
		}
		t.Name = name
		return saveTemp(h, t)
	}()
	if err != nil {
		return nil, err
	}
	parent := orDefault(job.CloneOf, owner)
	if by == "orchestrator" {
		parent = off.Orchestrator
	}
	tempAccess(h, name, parent)
	role, goal := "temp: "+job.Name, ""
	if job.CloneOf != "" {
		if r, err := h.Role(job.CloneOf); err == nil {
			role, goal = r.Role, r.Goal
		}
	}
	res, err := hireTemp(c, h, HireOpts{Name: name, Kind: job.Kind, Role: role, Goal: goal, Cwd: job.Cwd, Model: job.Model,
		Auto: off.Auto, Unsafe: off.AllowUnsandboxed, SbBin: sbBin, Timeout: tempStartWait, Temp: true,
		Worktree: isolated(&job, off.Project)})
	if err != nil {
		// Nothing of a temp that never came up stays on the roster.
		if _, rerr := h.Role(name); rerr == nil {
			_, _ = Fire(c, h, name)
		}
		ForgetTemp(h, name)
		return nil, err
	}
	m := h.Send(map[string]any{"to": name, "act": "request", "subject": job.Name, "conversation": name, "body": workOrder(h, t)}, boss, nil)
	t.Starting, t.Order = false, m.ID
	if err := saveTemp(h, t); err != nil {
		return nil, err
	}
	h.Log(map[string]any{"kind": "temp-started", "agent": name, "by": by, "boss": boss, "clone_of": job.CloneOf})
	return res, nil
}

func isolated(job *TempJob, project string) bool {
	return (job.Isolate == nil || *job.Isolate) && IsGitRepo(orDefault(job.Cwd, project))
}

func workOrder(h *hive.Hive, t *Temp) string {
	var b strings.Builder
	if t.CloneOf != "" {
		fmt.Fprintf(&b, "[TEMP COPY] You are a one-job copy of %s. Work as they would, on this one job.\n\n", t.CloneOf)
	}
	b.WriteString("[TEMP] You were hired for this one job. Nobody watches your terminal: work on your own and ask no interactive questions. The job:\n\n" + t.Objective)
	fmt.Fprintf(&b, "\n\n[WHEN FINISHED] Answer this message once: hive_reply(in_reply_to=<its id>, act=\"done\", body=<a short result and where the files are>). That ends your job: your pane closes and your folder is archived, so write first what must stay (deliverables in %s, code committed on your branch). Cannot do it: the same reply, saying what is missing. Never push to a remote.", filepath.Join(h.Root, "research"))
	if t.TokenCap > 0 {
		fmt.Fprintf(&b, "\n\n[TOKEN CAP] You have a budget of %d tokens (input, output and cache writes; cached reads do not count). At %d%% you are asked to wrap up, and above it you are stopped. Save your work as you go.", t.TokenCap, int(capWarnAt*100))
	}
	return b.String()
}

// tempAccess gives a temp what its parent may use of the connectors, at the
// parent's level, and no more (parent "": only what everyone may use).
// Cloud logins, unsandboxed runs and the like are never passed on: a hire
// does not have them.
func tempAccess(h *hive.Hive, name, parent string) {
	conns, err := LoadConnectors(h)
	if err != nil {
		return
	}
	changed := false
	for id, c := range conns {
		_, levelled := c.Access[name]
		open := len(c.Agents) == 0 || slices.Contains(c.Agents, "*")
		want, has := parent != "" && slices.Contains(c.Agents, parent), slices.Contains(c.Agents, name)
		switch {
		case open:
		case want && !has:
			c.Agents = append(slices.Clone(c.Agents), name)
		case !want && has:
			c.Agents = slices.DeleteFunc(slices.Clone(c.Agents), func(a string) bool { return a == name })
			if len(c.Agents) == 0 {
				c.Agents = []string{"-"} // nobody; an empty list would mean everyone
			}
		}
		if parent == "" && levelled {
			c.Access = maps.Clone(c.Access)
			delete(c.Access, name)
		}
		relevel := parent != "" && c.Level(parent) != AccessNone && c.Level(name) != c.Level(parent)
		if relevel {
			c.SetLevel(name, c.Level(parent))
		}
		if relevel || !open && want != has || parent == "" && levelled {
			conns[id], changed = c, true
		}
	}
	if changed {
		_ = SaveConnectors(h, conns)
	}
}

// ForgetTemp drops what the office keeps about an agent that left: its temp
// record, its grants, its pause and gates. Called by Fire.
func ForgetTemp(h *hive.Hive, name string) {
	h.ClearControls(name)
	if LoadTemp(h, name) != nil {
		_ = os.Remove(tempPath(h, name))
		tempAccess(h, name, "")
	}
}

// ProcessTempRequests takes the temps agents asked for. Returns the ones
// started (the orchestrator's, with auto-approve on).
func ProcessTempRequests(c *herdr.Client, h *hive.Hive, sbBin string) []string {
	off := h.Office()
	var started []string
	for _, who := range h.Members() {
		god := who == off.Orchestrator
		auto := god && AutoApproveHires(h)
		// With no desk free, or the office paused, the orchestrator's
		// requests keep their place in the queue.
		more := func() bool { return !auto || (deskFree(h) && !h.OfficePaused()) }
		requestsOf(h, who, tempDir, more, func(r agentRequest) {
			refuse := func(why string) {
				r.end(false, "[temp refused] "+hive.Clean(r.file, 60), strings.TrimSuffix(why, ".")+".")
			}
			var job TempJob
			if err := json.Unmarshal(r.raw, &job); err != nil {
				refuse("The request is not valid JSON: " + err.Error())
				return
			}
			if why := tempProblem(h, who); why != "" {
				refuse(why)
				return
			}
			owner, by := who, "agent"
			if god {
				owner, by = "", "orchestrator"
			}
			if err := checkJob(h, &job, owner); err != nil {
				refuse(err.Error())
				return
			}
			if auto {
				res, err := StartTemp(c, h, "", job, by, owner, sbBin)
				if err != nil {
					refuse(err.Error())
					return
				}
				started = append(started, res.Name)
				r.end(true, "[temp started] "+res.Name, tempStartedBody(job, res))
				return
			}
			name := tempName(h, owner, orDefault(job.ID, job.Name))
			p := PendingHire{HireRequest: HireRequest{Name: name, Role: "TEMP, one job (Enter or sb hires show reads it all)", Goal: job.Objective, Kind: job.Kind, Cwd: job.Cwd, Model: job.Model,
				Worktree: isolated(&job, off.Project)}, From: who, Temp: &job}
			if err := queuePending(c, h, p, "Temp request: "+name); err != nil {
				refuse("Could not queue the request: " + err.Error())
				return
			}
			r.end(true, "", "")
		})
	}
	return started
}

func tempStartedBody(job TempJob, res *Result) string {
	return fmt.Sprintf("%s started on \"%s\". Its done comes back to your inbox and it is archived then; no need to poll.", res.Name, job.Name)
}

// queuePending puts a request before the human: the same queue, popup and
// commands as a hire.
func queuePending(c *herdr.Client, h *hive.Hive, p PendingHire, title string) error {
	if IsPending(h, p.Name) {
		return fmt.Errorf("a request about %s is already waiting for the human", p.Name)
	}
	p.RequestedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := hive.WriteNoFollow(h.Root, pendingPath(h, p.Name), mustJSON(p), 0o644); err != nil {
		return err
	}
	h.Log(map[string]any{"kind": "hire-requested", "agent": p.Name, "from": p.From, "engine": p.Kind, "role": p.Role, "temp": p.Temp != nil, "archive": p.Archive})
	if c != nil {
		_ = c.Call("notification.show", map[string]any{"title": title, "sound": "request",
			"body": "from " + hive.Clean(p.From, 32) + ": " + hive.Clean(p.Role, 120) + " · prefix+d to review (Office: manage)"}, nil)
	}
	return nil
}

func mustJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return append(b, '\n')
}

// SweepTemps is the router's look at the running temps: archive the ones
// that reported done, warn and stop the ones over their token cap, and let
// go of the ones idle too long. live is herdr's state.
func SweepTemps(c *herdr.Client, h *hive.Hive, live map[string]herdr.Agent, now time.Time) []string {
	if len(Temps(h)) == 0 {
		return nil
	}
	defer h.Lock("temp-sweep")() // two routers never archive one temp twice
	self := os.Getenv("SB_AGENT")
	var gone []string
	for _, t := range Temps(h) {
		if t.Starting && now.Sub(t.SpawnedAt) < tempStartMax {
			continue
		}
		if _, err := h.Role(t.Name); err != nil {
			ForgetTemp(h, t.Name)
			continue
		}
		if t.Name == self {
			continue // this is the temp's own hook: closing its pane would end this pass halfway
		}
		a, up := live[t.Name]
		idle := !up || a.Status == "idle" || a.Status == "done"
		if done := latestDone(h, t.Name, t.SpawnedAt); done != nil {
			if !idle && now.Sub(done.at) < tempDoneGrace {
				continue // let it end its turn
			}
			forwardDone(h, &t, done)
			if release(c, h, &t, "done", "") {
				gone = append(gone, t.Name)
			}
			continue
		}
		used := tempTokens(h, &t)
		if t.TokenCap > 0 && used > t.TokenCap {
			if release(c, h, &t, "token cap", fmt.Sprintf("%s used %d tokens, over its cap of %d, and was stopped before it reported done.\n%s", t.Name, used, t.TokenCap, lastWords(h, t.Name))) {
				gone = append(gone, t.Name)
			}
			continue
		}
		if t.TokenCap > 0 && !t.CapWarned && float64(used) >= capWarnAt*float64(t.TokenCap) {
			t.CapWarned = true
			h.Send(map[string]any{"to": t.Name, "conversation": t.Name, "act": "inform", "subject": "Token budget almost spent: wrap up", "requires_reply": false,
				"body": fmt.Sprintf("You have used %d of your %d tokens. Wrap up now: save what you have, then answer your job's message with act=\"done\" saying what is finished, what is not and where the partial work is. Above the cap you are stopped without another warning.", used, t.TokenCap)}, t.Boss, nil)
		}
		// Idle: only time the office watched counts, and never time it was
		// held (halted, paused, at its provider's limit) or has mail to read.
		held := HumanHalted(h, t.Name) || Paused(h, t.Name, now)
		switch {
		case !idle || held || len(h.Unseen(t.Name, "nudged", h.Pending(t.Name))) > 0:
			t.IdleSince = time.Time{}
		case t.IdleSince.IsZero() || now.Sub(t.SeenAt) > tempSweepGapMax:
			t.IdleSince = now
		}
		t.SeenAt = now
		limit := time.Duration(h.Office().TempIdleMinutes) * time.Minute
		if limit <= 0 {
			limit = 20 * time.Minute
		}
		if !t.IdleSince.IsZero() && now.Sub(t.IdleSince) > limit {
			if release(c, h, &t, "idle", fmt.Sprintf("%s was idle for %d minutes and never reported done, so it was archived.\n%s", t.Name, int(now.Sub(t.IdleSince).Minutes()), lastWords(h, t.Name))) {
				gone = append(gone, t.Name)
			}
			continue
		}
		_ = saveTemp(h, &t)
	}
	return gone
}

func tempTokens(h *hive.Hive, t *Temp) int64 {
	s := cost.LoadState(h, t.Name)
	if s.Day != t.WorkDay {
		t.WorkPast += t.WorkSeen
		t.WorkDay, t.WorkSeen = s.Day, 0
	}
	t.WorkSeen = max(t.WorkSeen, int64(s.Work))
	return t.WorkPast + t.WorkSeen
}

// release archives a temp and tells its boss what it needs to know. Nothing
// is deleted: the folder with its mail goes to archive/, a worktree and its
// branch stay.
func release(c *herdr.Client, h *hive.Hive, t *Temp, why, note string) bool {
	branch, wt := WorktreeBranch(h, t.Name), Worktree(h, t.Name)
	ownFolder := false
	if r, err := h.Role(t.Name); err == nil {
		ownFolder = within(h.AgentDir(t.Name), r.Cwd)
	}
	var unread []string
	for _, m := range h.Pending(t.Name) {
		if m.ID != t.Order && !hive.Terminal(m.Act) {
			unread = append(unread, fmt.Sprintf("- %s %s from %s: \"%s\"", hive.Clean(m.Act, 12), m.ID, hive.Clean(m.From, 32), hive.Clean(m.Subject, 100)))
		}
	}
	dst, err := Fire(c, h, t.Name)
	if err != nil {
		h.Log(map[string]any{"kind": "temp-archive-failed", "agent": t.Name, "error": err.Error()})
		return false // tried again on the next pass
	}
	h.Log(map[string]any{"kind": "temp-archived", "agent": t.Name, "why": why, "archive": dst})
	var parts []string
	if note != "" {
		parts = append(parts, note)
	}
	if branch != "" {
		parts = append(parts, fmt.Sprintf("Its work is kept on the branch %s (worktree %s), for you to merge.", branch, wt))
	}
	if ownFolder {
		parts = append(parts, "It worked in its own folder, which is now "+dst+".")
	}
	if len(unread) > 0 {
		parts = append(parts, "These requests were still unread in its inbox and nobody is on them; send them to somebody else if they matter:\n"+strings.Join(unread, "\n"))
	}
	if len(parts) > 0 {
		informSystem(h, t.Boss, "[temp archived: "+why+"] "+t.Name, strings.Join(parts, "\n"))
	}
	return true
}

type sentMsg struct {
	m  hive.Message
	at time.Time
}

// sentSince are the messages name sent after since, oldest first. They are
// read from outbox/.sent, where the router leaves them with its own times.
func sentSince(h *hive.Hive, name string, since time.Time) []sentMsg {
	dir := filepath.Join(h.AgentDir(name), "outbox", ".sent")
	ents, _ := hive.ReadDirNoFollow(h.Root, dir)
	var out []sentMsg
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), "bad-") {
			continue
		}
		b, err := hive.ReadNoFollow(h.Root, filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m hive.Message
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, m.CreatedAt)
		if err != nil || at.Before(since.Truncate(time.Second)) {
			continue
		}
		out = append(out, sentMsg{m, at})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

func latestDone(h *hive.Hive, name string, since time.Time) *sentMsg {
	s := sentSince(h, name, since)
	for i := len(s) - 1; i >= 0; i-- {
		if s[i].m.Act == "done" {
			return &s[i]
		}
	}
	return nil
}

func lastWords(h *hive.Hive, name string) string {
	s := sentSince(h, name, time.Time{})
	if len(s) == 0 {
		return "It sent nothing before that."
	}
	m := s[len(s)-1].m
	body := strings.TrimSpace(m.Body)
	if r := []rune(body); len(r) > 1500 {
		body = string(r[:1499]) + "…"
	}
	return fmt.Sprintf("Its last message (%s, \"%s\"):\n%s", hive.Clean(m.Act, 12), hive.Clean(m.Subject, 100), orDefault(body, "(empty)"))
}

// forwardDone: a done addressed elsewhere (god, by habit) still reaches the
// one that started the temp.
func forwardDone(h *hive.Hive, t *Temp, d *sentMsg) {
	if d.m.InReplyTo != nil && *d.m.InReplyTo == t.Order {
		return // the router sends an answer to whoever asked, whatever its "to"
	}
	god := h.Office().Orchestrator
	got := func(who string) bool { return d.m.To == who || slices.Contains(d.m.Cc, who) }
	if got(t.Boss) || d.m.To == "broadcast" || t.Boss == god && (got("god") || got("human")) {
		return
	}
	h.Send(map[string]any{"to": t.Boss, "act": "done", "conversation": t.Name, "subject": "[temp done] " + t.Name, "body": orDefault(d.m.Body, "(no summary)")}, t.Name, nil)
}
