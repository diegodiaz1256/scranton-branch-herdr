package main

// sb job runs an action of the Office TUI that closes agent panes, in a
// process of its own. herdr kills a popup together with the pane it was
// opened over, so the popup that closes an office (or fires the agent you
// are looking at) dies in the middle of it: the job goes on in its own
// session and, with nobody left to read its answer, ends in a toast.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// job is what to do; Root is the office it is about.
type job struct {
	Do      string // close | open | stop-all | fire | rename
	Root    string
	Agent   string // fire
	Closing string // open: the office to close first
	Name    string // open; rename: the new name
	Project string
	WS      string
	God     bool
	Focus   bool   // open: go to its orchestrator's pane
	Tabs    string // open: own | ask | close | keep ("": the saved choice)
	Close   bool   // rename: close the office first
	// close, stop-all: closing time first (Graceful), or never (Now); by
	// default the office's graceful_close says. closing-time: a graceful
	// close.
	Graceful bool `json:",omitempty"`
	Now      bool `json:",omitempty"`
}

// jobResult is its outcome: what happened, or why it did not.
type jobResult struct{ Text, Err string }

func registerJobCmd() {
	register("job", "internal: an Office view action that closes panes (JSON on stdin)", func([]string) error {
		var j job
		if err := json.NewDecoder(os.Stdin).Decode(&j); err != nil {
			return err
		}
		c := herdr.New()
		office.HireBin = sbBin()
		text, err := j.run(c)
		r := jobResult{Text: text}
		if err != nil {
			r.Err = err.Error()
		}
		signal.Ignore(syscall.SIGPIPE)
		if json.NewEncoder(os.Stdout).Encode(r) != nil {
			toast(c, "Scranton Branch", strings.TrimSpace(text+" "+r.Err))
		}
		return nil
	})
}

func (j job) run(c *herdr.Client) (string, error) {
	h := &hive.Hive{Root: j.Root}
	graceful := !j.Now && (j.Graceful || office.GracefulByDefault(h))
	switch j.Do {
	case "closing-time":
		return closingJob(c, h, false)
	case "stop-all":
		if graceful {
			return closingJob(c, h, true)
		}
		stopped, err := office.StopAll(c, h)
		if err != nil {
			return "", fmt.Errorf("stop all: %w", err)
		}
		return fmt.Sprintf("stopped %d agent(s): %s", len(stopped), strings.Join(stopped, ", ")), nil
	case "fire":
		dst, err := office.Fire(c, h, j.Agent)
		if err != nil {
			return "", fmt.Errorf("fire: %w", err)
		}
		return j.Agent + " fired, archived in " + dst, nil
	case "close":
		if graceful {
			return closingJob(c, h, false)
		}
		stopped, err := office.CloseOffice(c, h)
		if err != nil {
			return "", fmt.Errorf("close %s: %w", h.Name(), err)
		}
		return fmt.Sprintf("office %s closed, %d agent(s) stopped", h.Name(), len(stopped)), nil
	case "rename":
		return renameOffice(c, h.Name(), j.Name, j.Close)
	case "open":
		if j.Closing != "" {
			if _, err := office.CloseOffice(c, &hive.Hive{Root: hive.OfficeRoot(office.Session(c), j.Closing)}); err != nil {
				return "", fmt.Errorf("office not opened: close %s: %w", j.Closing, err)
			}
		}
		h, msg, err := openOffice(c, j.Name, j.Project, j.WS, j.God, j.Tabs)
		switch {
		case h == nil:
			return "", fmt.Errorf("office not opened: %w", err)
		case err != nil:
			return "", fmt.Errorf("office %s is open, but %w", j.Name, err)
		}
		if a, err := office.LiveAgent(c, h, h.Office().Orchestrator); err == nil && a != nil && j.Focus {
			_ = c.Call("agent.focus", map[string]any{"target": a.PaneID}, nil)
		}
		return "office " + j.Name + " is open: " + msg, nil
	}
	return "", errors.New("unknown job " + j.Do)
}

// detached runs a job in its own process and waits for its outcome.
func (j job) detached() (string, error) {
	b, err := json.Marshal(j)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(sbBin(), "job")
	cmd.Stdin = strings.NewReader(string(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.Output()
	var r jobResult
	if json.Unmarshal(out, &r) != nil {
		if err == nil {
			err = errors.New("no answer from sb job")
		}
		return "", err
	}
	if r.Err != "" {
		return r.Text, errors.New(r.Err)
	}
	return r.Text, nil
}
