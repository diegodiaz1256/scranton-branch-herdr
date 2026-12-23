package main

// sb doctor's checks of a running office: its memory index, permission
// requests that wait too long, agents scattered over workspaces, connectors
// that fail. Each says how to fix it; --fix does what needs no choice.

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
	"scranton-branch-herdr/internal/office"
)

// staleAsk: a request that waited this long is one nobody saw.
const staleAsk = 30 * time.Minute

func doctorOffice(e doctorEnv, h *hive.Hive, add func(name, level, detail, fix string), repair func(func() (string, error))) {
	name := h.Name()

	if l := memory.FailingLine(h.Root); l != "" {
		add("memory "+name, docWarn, strings.TrimPrefix(l, "memory: "), "sb memory mine   (indexes what is left, in small batches)")
		repair(func() (string, error) {
			rep, err := memory.MinePass(h, memory.OpenPalace(h.Root))
			if err != nil {
				return "", err
			}
			if len(rep.Errors) > 0 {
				return "", fmt.Errorf("still fails: %s", hive.Clean(fmt.Sprint(rep.Errors), 300))
			}
			return "indexed: " + orDash(rep.Mined), nil
		})
	}

	// Permission requests: long ones, and those of an agent that is gone.
	var old, gone []office.PermAskReq
	for _, r := range office.WaitingAsks(h) {
		switch {
		case !office.SupervisorAlive(h, r.Agent):
			gone = append(gone, r)
		case time.Since(r.At) > staleAsk:
			old = append(old, r)
		}
	}
	line := func(rs []office.PermAskReq) string {
		var l []string
		for _, r := range rs {
			l = append(l, fmt.Sprintf("%s (%s)", hive.Clean(r.Agent, 32), office.WaitTime(r.At, time.Now())))
		}
		return strings.Join(l, ", ")
	}
	if len(old) > 0 {
		add("approvals "+name, docWarn, "wait for you: "+line(old), "Alt+Y (Office: approvals)")
	}
	if len(gone) > 0 {
		add("stale asks "+name, docWarn, "of agents that no longer run: "+line(gone), "deny them: Alt+Y (Office: approvals)")
		repair(func() (string, error) {
			for _, r := range gone {
				if _, err := office.AnswerAskVia(h, r.ID, false, false, "the agent no longer runs", "sb doctor"); err != nil {
					return "", err
				}
			}
			return fmt.Sprintf("%d denied", len(gone)), nil
		})
	}

	if e.client != nil {
		if names, _, err := office.Strays(e.client, h); err == nil && len(names) > 0 {
			add("workspace "+name, docWarn, "outside the office's workspace: "+strings.Join(names, ", "), "sb office gather   (they keep running)")
			repair(func() (string, error) { return gatherOffice(e.client, h) })
		}
	}

	conns, err := office.LoadConnectors(h)
	if err != nil {
		add("connectors "+name, docFail, "their file cannot be read: "+hive.Clean(err.Error(), 160), "")
		return
	}
	tested := connect.LoadStatus(h)
	var ids []string
	for id := range conns {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if p, ok := connect.PackageOf(conns[id]); ok && !p.Pinned() {
			c := conns[id]
			add("version "+id+" "+name, docInfo, "runs the newest "+p.Name+" each time it starts", "sb connectors update "+id+"   (pins the version)")
			repair(func() (string, error) {
				v, err := latestVersion(p, 30*time.Second)
				if err != nil {
					return "", err
				}
				if c, err = connect.WithVersion(c, v); err != nil {
					return "", err
				}
				return "pinned to " + v, saveConnector(h, id, &c)
			})
		}
		st, ok := tested[id]
		switch word, why := connect.State(conns[id], st, ok); word {
		case "failing":
			if !st.At.IsZero() {
				why += " (tested " + st.At.Local().Format("2006-01-02 15:04") + ")"
			}
			add("connector "+id+" "+name, docWarn, hive.Clean(why, 200), "sb connectors test "+id)
			repair(func() (string, error) {
				if st := connect.Test(h, id, 30*time.Second); !st.OK {
					return "", fmt.Errorf("still fails: %s", hive.Clean(st.Msg, 200))
				}
				return "answers again", nil
			})
		case "needs secret":
			add("connector "+id+" "+name, docWarn, "needs a secret: "+hive.Clean(why, 160), "Setup → Connectors: give it the secret")
		}
	}
}

// errLines is "name: why" for each failure.
func errLines(m map[string]error) string {
	var l []string
	for n, err := range m {
		l = append(l, n+": "+err.Error())
	}
	slices.Sort(l)
	return strings.Join(l, "; ")
}
