package office

// Archive requests: the orchestrator lets go of an agent. In the original
// app (tempWorkers.ts archiveRequestProblem) a temp the asker started is
// archived at once and anyone else is refused with "ask the human about
// anyone else". Here that asking is built in: for anyone else the
// orchestrator's request waits for the human in the hire queue, approved or
// rejected like a hire. Auto-approving hires never approves an archive.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// ArchiveRequest is agents/<id>/archive-requests/*.json.
type ArchiveRequest struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
}

// archiveProblem is why who may not ask to archive name; own says it is a
// temp who started, archived without asking.
func archiveProblem(h *hive.Hive, who, name string) (own bool, problem string) {
	god := h.Office().Orchestrator
	if name == "" {
		return false, `missing "id"`
	}
	r, err := h.Role(name)
	switch {
	case err != nil:
		return false, fmt.Sprintf("there is no agent %q", hive.Clean(name, 40))
	case name == who:
		return false, "you cannot archive yourself"
	case r.Orchestrator || name == god:
		return false, "the orchestrator cannot be archived this way"
	}
	if t := LoadTemp(h, name); t != nil && t.Boss == who && t.HiredBy != "human" {
		return true, ""
	}
	if who != god {
		return false, fmt.Sprintf("%s was not started by you: you may archive only the temps you started. Ask god about anyone else", name)
	}
	return false, ""
}

// ProcessArchiveRequests takes the archive requests agents filed. Returns
// the temps archived at once.
func ProcessArchiveRequests(c *herdr.Client, h *hive.Hive) []string {
	var gone []string
	for _, who := range h.Members() {
		requestsOf(h, who, archiveDir, nil, func(r agentRequest) {
			var req ArchiveRequest
			_ = json.Unmarshal(r.raw, &req) // unreadable: refused below as missing its id
			req.ID = strings.TrimSpace(req.ID)
			refuse := func(why string) {
				r.end(false, "[archive refused] "+hive.Clean(orDefault(req.ID, r.file), 40), "Your request was refused: "+why+".")
			}
			own, why := archiveProblem(h, who, req.ID)
			if why != "" {
				refuse(why)
				return
			}
			if own {
				dst, err := Fire(c, h, req.ID)
				if err != nil {
					refuse(err.Error())
					return
				}
				gone = append(gone, req.ID)
				r.end(true, "[temp archived] "+req.ID, req.ID+" was archived as you asked. Its folder and mail are kept in "+dst+"; work committed on its branch stays.")
				return
			}
			x, _ := h.Role(req.ID)
			p := PendingHire{From: who, Archive: true, HireRequest: HireRequest{Name: req.ID, Kind: x.Kind, Cwd: x.Cwd,
				Role: "ARCHIVE " + req.ID + " (it leaves the office): " + orDefault(hive.Clean(req.Reason, 200), "no reason given")}}
			if err := queuePending(c, h, p, "Archive request: "+req.ID); err != nil {
				refuse(err.Error())
				return
			}
			r.end(true, "", "")
		})
	}
	return gone
}

// approveOther: the human said yes to a temp or to an archive request.
func approveOther(c *herdr.Client, h *hive.Hive, p *PendingHire, claim, sbBin string) (*Result, error) {
	if p.Archive {
		role, err := h.Role(p.Name)
		if err != nil {
			archivePending(h, claim, ".rejected", p.Name)
			return nil, fmt.Errorf("%s is no longer in the office", p.Name)
		}
		dst, err := Fire(c, h, p.Name)
		if err != nil {
			_ = os.Rename(claim, pendingPath(h, p.Name))
			return nil, err
		}
		archivePending(h, claim, ".approved", p.Name)
		informHuman(h, p.From, "inform", "[archived] "+p.Name, "The human approved it: "+p.Name+" left the office. Its folder and mail are kept in "+dst+".")
		return &Result{Name: p.Name, Status: "archived", Sandbox: role.Sandbox, Note: "archived: " + dst}, nil
	}
	job := *p.Temp
	// What the human may have edited in the review wins.
	job.Kind, job.Cwd, job.Model = p.Kind, p.Cwd, p.Model
	wt := p.Worktree
	job.Isolate = &wt
	by, owner := "agent", p.From
	if p.From == h.Office().Orchestrator {
		by, owner = "orchestrator", ""
	}
	res, err := StartTemp(c, h, p.Name, job, by, owner, sbBin)
	if err != nil {
		_ = os.Rename(claim, pendingPath(h, p.Name))
		return nil, err
	}
	archivePending(h, claim, ".approved", p.Name)
	h.Log(map[string]any{"kind": "hire-approved", "agent": p.Name, "from": p.From, "temp": true})
	informHuman(h, p.From, "inform", "[temp started] "+p.Name, "The human approved it. "+tempStartedBody(job, res))
	return res, nil
}

func informHuman(h *hive.Hive, to, act, subject, body string) {
	if to != "" {
		h.Send(map[string]any{"to": to, "act": act, "subject": subject, "body": body, "requires_reply": false}, "human", nil)
	}
}

// refusal is what the asker hears when the human says no.
func refusal(p *PendingHire) (subject, body string) {
	switch {
	case p.Archive:
		return "[archive refused] " + p.Name, "The human keeps " + p.Name + " in the office."
	case p.Temp != nil:
		return "[temp refused] " + p.Name, "The human declined the temp " + p.Name + "."
	}
	return "[hire refused] " + p.Name, "The human declined the hire of " + p.Name + "."
}
