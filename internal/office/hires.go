package office

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// HireRequest is what the orchestrator writes to agents/<self>/hires/<name>.json.
type HireRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Goal string `json:"goal"`
	Kind string `json:"kind"`
	Cwd  string `json:"cwd"`
	Model string `json:"model,omitempty"`
}

// ProcessHires starts the agents the orchestrator asked for. One request,
// one agent: the file is moved out (hires/.done or hires/.failed) before
// anything else can see it again, a live name is adopted, a slow start is
// adopted, nothing is retried. The answer goes to the requester's inbox.
func ProcessHires(c *herdr.Client, h *hive.Hive, sbBin string) []string {
	off := h.Office()
	var started []string
	for _, who := range h.Members() {
		dir := filepath.Join(h.AgentDir(who), "hires")
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var names []string
		for _, e := range ents {
			// A claimed file (.claimed-x.json) is another router's work in
			// progress, not a new request (real-Claude E2E: it was hired again).
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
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
			reply := func(ok bool, subject, body string) {
				dest := ".done"
				if !ok {
					dest = ".failed"
				}
				_ = os.MkdirAll(filepath.Join(dir, dest), 0o755)
				_ = os.Rename(claim, filepath.Join(dir, dest, f))
				h.Send(map[string]any{"to": who, "act": "inform", "subject": subject, "body": body, "requires_reply": false}, "system", nil)
			}
			var req HireRequest
			b, _ := os.ReadFile(claim)
			if err := json.Unmarshal(b, &req); err != nil {
				reply(false, "[hire refused] "+f, "The hire request is not valid JSON: "+err.Error())
				continue
			}
			if req.Name == "" {
				req.Name = strings.TrimSuffix(f, ".json")
			}
			if who != off.Orchestrator {
				reply(false, "[hire refused] "+req.Name, "Only the orchestrator hires. Ask god for the agent you need.")
				continue
			}
			if req.Cwd == "" {
				if r, err := h.Role(who); err == nil {
					req.Cwd = r.Cwd
				}
			}
			if req.Model == "" && (req.Kind == "" || req.Kind == "claude") {
				req.Model = off.Model
			}
			res, err := Hire(c, h, HireOpts{Name: req.Name, Kind: req.Kind, Role: req.Role, Goal: req.Goal, Cwd: req.Cwd,
				Model: req.Model, Auto: off.Auto, Unsafe: off.AllowUnsandboxed, SbBin: sbBin})
			if err != nil {
				reply(false, "[hire refused] "+req.Name, err.Error())
				continue
			}
			started = append(started, req.Name)
			body := fmt.Sprintf("%s is on the floor in pane %s (state %s, sandbox %s).", res.Name, res.Pane, res.Status, res.Sandbox)
			if res.Note != "" {
				body += " " + res.Note
			}
			reply(true, "[hired] "+req.Name, body+" Dispatch work to it with hive_send.")
		}
	}
	return started
}
