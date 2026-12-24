package main

// Machine-readable output for clients outside herdr (a Stream Deck plugin,
// scripts): `sb status --json`, `sb office list --json`, `sb hires list
// --json` and `sb avatars --json`. The text output is for people and may
// change; these keep their shape. "v" is the format's version: fields may
// be added within one, never renamed or removed.

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

const jsonVersion = 1

func printJSON(v any) error { return printJSONTo(os.Stdout, v) }

func printJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

type agentJSON struct {
	Name      string `json:"name"`       // sb's name: what sb commands take
	HerdrName string `json:"herdr_name"` // herdr's name (<office>_<name>), "" offline
	Display   string `json:"display"`    // the name shown for it
	Number    int    `json:"number"`     // its Alt+N number, 0 past 9
	Role      string `json:"role"`
	Engine    string `json:"engine"`
	// State is the dashboard's: offline, crashed, approval, HALTED,
	// paused, breaker, limited, else herdr's (idle, working, blocked,
	// done, starting). HerdrState is herdr's alone ("" offline).
	State      string         `json:"state"`
	HerdrState string         `json:"herdr_state"`
	Reason     string         `json:"reason"` // why it does not move: "waiting for tests", "usage limit until 15:00"; "" when it does or has nothing to wait for
	God        bool           `json:"god"`
	Live       bool           `json:"live"`
	Pane       string         `json:"pane"`
	Workspace  string         `json:"workspace"`
	Unread     int            `json:"unread"` // what needs it: new, and requests not answered; Mail has them by state
	Mail       hive.MailCount `json:"mail"`
	Held       string         `json:"held"`   // why its mail waits though it is idle: dialog, halted, paused, breaker, limit, backoff, draft; "" when it does not
	Asking     int            `json:"asking"` // its permission requests waiting for you
	Halted     bool           `json:"halted"` // by you (sb halt)
	Paused     bool           `json:"paused"`
	Crashed    bool           `json:"crashed"`
	CostState  string         `json:"cost_state"` // "halted", "limited" or ""
	Sandbox    string         `json:"sandbox"`
	Task       string         `json:"task"` // what it does now, "" when nothing
	Color      int            `json:"color"`
	ColorHex   string         `json:"color_hex"`
	Icon       string         `json:"icon"` // Nerd Font glyph (or ASCII, per SB_ICONS)
}

type askJSON struct {
	ID      string    `json:"id"`
	Agent   string    `json:"agent"`
	Tool    string    `json:"tool"`
	Summary string    `json:"summary"`
	At      time.Time `json:"at"`
}

type hireJSON struct {
	Name        string `json:"name"`
	Role        string `json:"role"`
	Engine      string `json:"engine"`
	Cwd         string `json:"cwd"`
	From        string `json:"from"`
	RequestedAt string `json:"requested_at"`
	Temp        bool   `json:"temp"`
	Archive     bool   `json:"archive"`
}

type approvalsJSON struct {
	Total       int        `json:"total"`
	Permissions []askJSON  `json:"permissions"`
	Hires       []hireJSON `json:"hires"`
}

type statusJSON struct {
	V           int           `json:"v"`
	Session     string        `json:"session"`
	Office      string        `json:"office"`
	Hive        string        `json:"hive"`
	Project     string        `json:"project"`
	Workspace   string        `json:"workspace"`
	HumanUnread int           `json:"human_unread"`
	Agents      []agentJSON   `json:"agents"`
	Approvals   approvalsJSON `json:"approvals"`
	Memory      memoryJSON    `json:"memory"`
}

// memoryJSON is the shared memory's index.
type memoryJSON struct {
	LastIndexed  *time.Time `json:"last_indexed"`  // null: never
	FailingSince *time.Time `json:"failing_since"` // null: it works
	Waiting      int        `json:"waiting"`       // notes not indexed yet
	Error        string     `json:"error"`
}

func memoryStatus(h *hive.Hive) memoryJSON {
	s := memory.LoadState(h.Root)
	at := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	m := memoryJSON{LastIndexed: at(s.LastIndexed), FailingSince: at(s.FailingSince), Waiting: s.Waiting}
	if m.FailingSince != nil {
		m.Error = hive.Clean(s.LastError, 300)
	}
	return m
}

func hiresJSON(h *hive.Hive) []hireJSON {
	out := []hireJSON{}
	for _, p := range office.PendingHires(h) {
		out = append(out, hireJSON{Name: p.Name, Role: p.Role, Engine: orDefaultStr(p.Kind, "claude"), Cwd: p.Cwd,
			From: p.From, RequestedAt: p.RequestedAt, Temp: p.Temp != nil, Archive: p.Archive})
	}
	return out
}

func approvals(h *hive.Hive) approvalsJSON {
	a := approvalsJSON{Permissions: []askJSON{}, Hires: hiresJSON(h)}
	for _, r := range office.WaitingAsks(h) {
		a.Permissions = append(a.Permissions, askJSON{ID: r.ID, Agent: r.Agent, Tool: r.Tool, Summary: r.Summary(200), At: r.At})
	}
	a.Total = len(a.Permissions) + len(a.Hires)
	return a
}

func officeStatusJSON(c *herdr.Client, h *hive.Hive) statusJSON {
	o := h.Office()
	live, _ := office.LiveAgents(c, h)
	order := office.Order(h)
	mode := office.IconMode(h)
	st := statusJSON{V: jsonVersion, Session: herdr.SessionName(c.Socket), Office: h.Name(), Hive: h.Root,
		Project: o.Project, Workspace: o.Workspace, HumanUnread: len(h.Pending("human")), Agents: []agentJSON{}, Approvals: approvals(h), Memory: memoryStatus(h)}
	for _, r := range manageRows(c, h) {
		av := avatar.For(r.Name, r.Role, r.Engine, r.God, mode)
		a := agentJSON{Name: r.Name, Display: office.DisplayName(h, r.Name), Role: r.Role, Engine: r.Engine,
			State: rowState(r), Reason: r.Why, God: r.God, Live: r.Live, Pane: r.Pane, Unread: r.Unread, Mail: r.Mail, Asking: r.Asking,
			Halted: r.HumanHalted, Paused: r.Paused, Crashed: r.Crashed, CostState: r.CostState, Sandbox: r.Sandbox,
			Task: r.Task, Color: av.Color, ColorHex: av.ColorHex(), Icon: av.Icon}
		if i := slices.Index(order, r.Name); i >= 0 && i < 9 {
			a.Number = i + 1
		}
		if l, ok := live[r.Name]; ok {
			a.HerdrName, a.HerdrState, a.Workspace = office.HerdrName(h, r.Name), l.Status, l.WorkspaceID
			if l.Status == "idle" || l.Status == "done" {
				a.Held = office.WakeHeld(h, r.Name)
			}
		}
		st.Agents = append(st.Agents, a)
	}
	return st
}

type officeJSON struct {
	Name      string    `json:"name"`
	Project   string    `json:"project"`
	Hive      string    `json:"hive"`
	Agents    int       `json:"agents"`
	LastUsed  time.Time `json:"last_used"`
	Open      bool      `json:"open"`      // running in this herdr server
	Workspace string    `json:"workspace"` // the herdr workspace it is bound to
}

func officesJSON(c *herdr.Client) []officeJSON {
	running := office.RunningOffices(c)
	out := []officeJSON{}
	for _, o := range hive.ListOffices(office.Session(c)) {
		h := &hive.Hive{Root: o.Root}
		out = append(out, officeJSON{Name: o.Name, Project: o.Project, Hive: o.Root, Agents: o.Agents, LastUsed: o.LastUsed,
			Open: slices.Contains(running, o.Name), Workspace: h.Office().Workspace})
	}
	return out
}

type avatarJSON struct {
	Name     string     `json:"name"`
	Role     string     `json:"role"`
	Color    int        `json:"color"`
	ColorHex string     `json:"color_hex"`
	Icon     string     `json:"icon"`
	Prop     string     `json:"prop"`
	Pixels   [][]string `json:"pixels"` // 14x14 "#rrggbb", "" transparent
}

// avatarsJSON: one portrait per "name[:role]" (the role picks its prop).
func avatarsJSON(names []string, mode avatar.Mode) []avatarJSON {
	out := []avatarJSON{}
	for _, n := range names {
		name, role, _ := strings.Cut(n, ":")
		a := avatar.Of(name, role, "", mode)
		out = append(out, avatarJSON{Name: name, Role: role, Color: a.Color, ColorHex: a.ColorHex(), Icon: a.Icon, Prop: a.Prop(), Pixels: a.Pixels()})
	}
	return out
}

// hasJSON removes "--json" from args and says whether it was there.
func hasJSON(args []string) ([]string, bool) {
	i := slices.Index(args, "--json")
	if i < 0 {
		return args, false
	}
	return slices.Delete(slices.Clone(args), i, i+1), true
}
