package herdr

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// Agent is herdr's AgentInfo (the fields sb reads).
type Agent struct {
	Name           string            `json:"name"`
	Agent          string            `json:"agent"`
	Status         string            `json:"agent_status"`
	PaneID         string            `json:"pane_id"`
	TerminalID     string            `json:"terminal_id"` // stays when the pane moves (its pane id changes)
	TabID          string            `json:"tab_id"`
	WorkspaceID    string            `json:"workspace_id"`
	Cwd            string            `json:"cwd"`
	ForegroundCwd  string            `json:"foreground_cwd"`
	Tokens         map[string]string `json:"tokens"`
	StateChangeSeq int64             `json:"state_change_seq"`
	// AgentSession: the CLI's own session, when herdr knows it (resume key).
	AgentSession *AgentSession `json:"agent_session,omitempty"`
}

// AgentSession is herdr's AgentSessionInfo.
type AgentSession struct {
	Source string `json:"source"`
	Agent  string `json:"agent"`
	Kind   string `json:"kind"` // id | path
	Value  string `json:"value"`
}

// Pane is herdr's PaneInfo (the fields sb reads).
type Pane struct {
	PaneID      string `json:"pane_id"`
	TabID       string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	Status      string `json:"agent_status"`
	Agent       string `json:"agent"`
	Name        string `json:"name"`
	Label       string `json:"label"`
	Cwd         string `json:"cwd"`
}

// Ping checks the server answers.
func (c *Client) Ping() error { return c.CallTimeout("ping", nil, nil, 2*time.Second) }

// Agents lists the live agents.
func (c *Client) Agents() ([]Agent, error) {
	var r struct {
		Agents []Agent `json:"agents"`
	}
	err := c.Call("agent.list", nil, &r)
	return r.Agents, err
}

// AgentGet resolves one agent by name or pane id.
func (c *Client) AgentGet(target string) (*Agent, error) {
	var r struct {
		Agent Agent `json:"agent"`
	}
	if err := c.Call("agent.get", map[string]any{"target": target}, &r); err != nil {
		return nil, err
	}
	return &r.Agent, nil
}

// AgentStart starts a recognised agent CLI in an existing shell pane.
func (c *Client) AgentStart(name, kind, pane string, args []string, timeout time.Duration) (*Agent, error) {
	p := map[string]any{"name": name, "kind": kind, "pane_id": pane, "args": args}
	if timeout > 0 {
		p["timeout_ms"] = timeout.Milliseconds()
	}
	var r struct {
		Agent Agent `json:"agent"`
	}
	err := c.CallTimeout("agent.start", p, &r, timeout+10*time.Second)
	if err != nil {
		return nil, err
	}
	return &r.Agent, nil
}

// AgentPrompt submits text to an agent. With wait > 0 it also waits (server
// side) for the first settled state after the prompt.
func (c *Client) AgentPrompt(target, text string, wait time.Duration) error {
	p := map[string]any{"target": target, "text": text}
	if wait > 0 {
		p["wait"] = map[string]any{"timeout_ms": wait.Milliseconds()}
	}
	return c.CallTimeout("agent.prompt", p, nil, wait+10*time.Second)
}

// Panes lists panes (all workspaces when ws is empty).
func (c *Client) Panes(ws string) ([]Pane, error) {
	p := map[string]any{}
	if ws != "" {
		p["workspace_id"] = ws
	}
	var r struct {
		Panes []Pane `json:"panes"`
	}
	err := c.Call("pane.list", p, &r)
	return r.Panes, err
}

// PaneRuns: does a process whose command line holds every word run in the
// foreground of pane? (true when herdr cannot tell).
func (c *Client) PaneRuns(pane string, words ...string) bool {
	var r struct {
		Info struct {
			Procs []struct {
				Argv []string `json:"argv"`
			} `json:"foreground_processes"`
		} `json:"process_info"`
	}
	if err := c.Call("pane.process_info", map[string]any{"pane_id": pane}, &r); err != nil || len(r.Info.Procs) == 0 {
		return true
	}
	for _, p := range r.Info.Procs {
		all := true
		for _, w := range words {
			all = all && slices.Contains(p.Argv, w)
		}
		if all {
			return true
		}
	}
	return false
}

// LayoutPane is one leaf of layout.apply.
type LayoutPane struct {
	Type    string            `json:"type"` // "pane"
	Command []string          `json:"command,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Label   string            `json:"label,omitempty"`
}

// NewTabWithPane opens a new tab holding one pane that runs command (a shell
// when empty) with env. It returns the pane id.
func (c *Client) NewTabWithPane(ws, label string, leaf LayoutPane) (string, error) {
	leaf.Type = "pane"
	p := map[string]any{"root": leaf, "focus": false}
	if ws != "" {
		p["workspace_id"] = ws
	}
	if label != "" {
		p["tab_label"] = label
	}
	var raw json.RawMessage
	if err := c.Call("layout.apply", p, &raw); err != nil {
		return "", err
	}
	return firstPaneID(raw), nil
}

// firstPaneID digs the first "pane_id" out of a layout response.
func firstPaneID(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	var walk func(any) string
	walk = func(x any) string {
		switch t := x.(type) {
		case map[string]any:
			if s, ok := t["pane_id"].(string); ok && s != "" {
				return s
			}
			for _, k := range []string{"panes", "root", "layout", "tab", "first", "second", "pane"} {
				if s := walk(t[k]); s != "" {
					return s
				}
			}
			for _, v := range t {
				if s := walk(v); s != "" {
					return s
				}
			}
		case []any:
			for _, v := range t {
				if s := walk(v); s != "" {
					return s
				}
			}
		}
		return ""
	}
	return walk(v)
}

// Workspaces lists workspace ids.
func (c *Client) Workspaces() ([]string, error) {
	var r struct {
		Workspaces []struct {
			ID string `json:"workspace_id"`
		} `json:"workspaces"`
	}
	if err := c.Call("workspace.list", nil, &r); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(r.Workspaces))
	for _, w := range r.Workspaces {
		out = append(out, w.ID)
	}
	return out, nil
}

// WorkspaceLabels maps each workspace id to its label ("" when herdr does
// not say).
func (c *Client) WorkspaceLabels() (map[string]string, error) {
	var r struct {
		Workspaces []struct {
			ID    string `json:"workspace_id"`
			Label string `json:"label"`
		} `json:"workspaces"`
	}
	if err := c.Call("workspace.list", nil, &r); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(r.Workspaces))
	for _, w := range r.Workspaces {
		out[w.ID] = w.Label
	}
	return out, nil
}

// WorkspaceRename gives a workspace a new label.
func (c *Client) WorkspaceRename(id, label string) error {
	return c.Call("workspace.rename", map[string]any{"workspace_id": id, "label": label}, nil)
}

// WorkspaceCreate makes a workspace and returns its id.
func (c *Client) WorkspaceCreate(cwd, label string) (string, error) {
	var r struct {
		Workspace struct {
			ID string `json:"workspace_id"`
		} `json:"workspace"`
	}
	err := c.Call("workspace.create", map[string]any{"cwd": cwd, "label": label, "focus": false}, &r)
	return r.Workspace.ID, err
}

// ReportMetadata sets display-only metadata on a pane (sidebar tokens etc.).
func (c *Client) ReportMetadata(pane string, p map[string]any) error {
	p["pane_id"] = pane
	if _, ok := p["source"]; !ok {
		p["source"] = "plugin:scranton-branch"
	}
	return c.Call("pane.report_metadata", p, nil)
}

// ReportWorkspaceMetadata sets display-only tokens on a workspace (null
// clears one).
func (c *Client) ReportWorkspaceMetadata(ws string, tokens map[string]any) error {
	return c.Call("workspace.report_metadata", map[string]any{"workspace_id": ws, "source": "plugin:scranton-branch", "tokens": tokens}, nil)
}

// PaneRead is a pane's text: source visible|recent|…, format text|ansi.
func (c *Client) PaneRead(pane, source, format string, lines int) (string, error) {
	var r struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
	}
	p := map[string]any{"pane_id": pane, "source": source, "format": format}
	if lines > 0 {
		p["lines"] = lines
	}
	err := c.Call("pane.read", p, &r)
	return r.Read.Text, err
}

// Notify shows a herdr toast.
func (c *Client) Notify(title, body string) error {
	return c.Call("notification.show", map[string]any{"title": title, "body": body}, nil)
}

// WaitOutput waits until a pane's recent output contains match.
func (c *Client) WaitOutput(pane, match string, timeout time.Duration) error {
	return c.CallTimeout("pane.wait_for_output", map[string]any{
		"pane_id": pane, "source": "recent", "match": map[string]any{"type": "substring", "value": match},
		"timeout_ms": timeout.Milliseconds(),
	}, nil, timeout+5*time.Second)
}

// PaneMoveToTab moves a running pane to a new tab of workspace ws. A pane
// that goes to another workspace gets a new id: returned, with the workspace
// it is in. ws "": a new workspace of its own, called label.
func (c *Client) PaneMoveToTab(pane, ws, label string) (id, in string, err error) {
	dest := map[string]any{"type": "new_tab", "workspace_id": ws}
	if ws == "" {
		dest = map[string]any{"type": "new_workspace"}
	}
	if label != "" {
		dest["label"] = label
	}
	var res struct {
		Move struct {
			Changed bool   `json:"changed"`
			Reason  string `json:"reason"`
			Pane    struct {
				ID string `json:"pane_id"`
				WS string `json:"workspace_id"`
			} `json:"pane"`
		} `json:"move_result"`
	}
	r := &res.Move
	move := func() error {
		return c.Call("pane.move", map[string]any{"pane_id": pane, "destination": dest, "focus": false}, &res)
	}
	err = move()
	if err == nil && !r.Changed && r.Reason == "zoomed_tab" {
		if err = c.Call("pane.zoom", map[string]any{"pane_id": pane, "mode": "off"}, nil); err == nil {
			err = move()
		}
	}
	if err != nil {
		return "", "", err
	}
	if !r.Changed {
		if r.Reason == "" {
			r.Reason = "it gave no reason"
		}
		return "", "", errors.New("herdr did not move the pane: " + r.Reason)
	}
	if r.Pane.ID == "" {
		r.Pane.ID = pane
	}
	if r.Pane.WS == "" {
		r.Pane.WS = ws
	}
	return r.Pane.ID, r.Pane.WS, nil
}

// PaneClose closes a pane.
func (c *Client) PaneClose(pane string) error {
	return c.Call("pane.close", map[string]any{"pane_id": pane}, nil)
}

// Tab is herdr's TabInfo (the fields sb reads).
type Tab struct {
	TabID       string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
	Number      int    `json:"number"`
	PaneCount   int    `json:"pane_count"`
	Focused     bool   `json:"focused"`
}

// Tabs lists the tabs of workspace ws (all workspaces when ws is empty).
func (c *Client) Tabs(ws string) ([]Tab, error) {
	p := map[string]any{}
	if ws != "" {
		p["workspace_id"] = ws
	}
	var r struct {
		Tabs []Tab `json:"tabs"`
	}
	err := c.Call("tab.list", p, &r)
	return r.Tabs, err
}

// TabClose closes a tab with all its panes (and what runs in them).
func (c *Client) TabClose(tab string) error {
	return c.Call("tab.close", map[string]any{"tab_id": tab}, nil)
}

// PaneProc is one foreground process of a pane.
type PaneProc struct {
	Name    string   `json:"name"`
	Argv    []string `json:"argv"`
	Cmdline string   `json:"cmdline"`
}

// Text is the process as the human would type it: its command line, else
// its name.
func (p PaneProc) Text() string {
	if s := strings.TrimSpace(p.Cmdline); s != "" {
		return s
	}
	if len(p.Argv) > 0 {
		return strings.Join(p.Argv, " ")
	}
	return p.Name
}

// PaneProcs lists the foreground processes of pane; ok is false when herdr
// cannot tell.
func (c *Client) PaneProcs(pane string) (procs []PaneProc, ok bool) {
	var r struct {
		Info struct {
			Procs []PaneProc `json:"foreground_processes"`
		} `json:"process_info"`
	}
	if err := c.Call("pane.process_info", map[string]any{"pane_id": pane}, &r); err != nil {
		return nil, false
	}
	return r.Info.Procs, true
}
