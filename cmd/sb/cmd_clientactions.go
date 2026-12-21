package main

// Actions a client of herdr's socket runs with plugin.action.invoke (a
// Stream Deck key, a script): they take what they act on from the
// invocation's context, never from a popup. restart and restart-force:
// the focused pane's agent. approval-allow and approval-deny: the oldest
// permission request of the focused pane's agent, else the office's
// oldest. hire-approve and hire-reject: the hire request named in
// selected_text, else the oldest. office-open: the office named in
// selected_text.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// pickAsk is the oldest waiting permission request of agent, else of the
// office.
func pickAsk(h *hive.Hive, agent string) (office.PermAskReq, error) {
	asks := office.WaitingAsks(h) // oldest first
	if len(asks) == 0 {
		return office.PermAskReq{}, errors.New("no permission request waits for you")
	}
	if agent != "" {
		if i := slices.IndexFunc(asks, func(r office.PermAskReq) bool { return r.Agent == agent }); i >= 0 {
			return asks[i], nil
		}
	}
	return asks[0], nil
}

// pickHire is the hire request named name, else the oldest.
func pickHire(h *hive.Hive, name string) (string, error) {
	ps := office.PendingHires(h)
	if len(ps) == 0 {
		return "", errors.New("no hire request waits for you")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ps[0].Name, nil
	}
	if !slices.ContainsFunc(ps, func(p office.PendingHire) bool { return p.Name == name }) {
		return "", fmt.Errorf("no hire request from %q waits", name)
	}
	return name, nil
}

// officeOpenAction focuses the office named in the selected text, opening
// it first when it is not open.
func officeOpenAction(c *herdr.Client, p pluginCtx) error {
	name := strings.TrimSpace(p.SelectedText)
	s := office.Session(c)
	if !hive.NameRe.MatchString(name) || !hive.OfficeExists(s, name) {
		err := fmt.Errorf("no office %q (office-open takes the office's name as selected_text)", name)
		toast(c, "Office: open", err.Error())
		return err
	}
	h := &hive.Hive{Root: hive.OfficeRoot(s, name)}
	if ws := h.Office().Workspace; slices.Contains(office.RunningOffices(c), name) && ws != "" {
		if err := c.Call("workspace.focus", map[string]any{"workspace_id": ws}, nil); err == nil {
			return nil
		}
	}
	h, msg, err := openOffice(c, name, "", "", true, "")
	if err != nil {
		toast(c, "Office: open", err.Error())
		return err
	}
	if ws := h.Office().Workspace; ws != "" {
		_ = c.Call("workspace.focus", map[string]any{"workspace_id": ws}, nil)
	}
	toast(c, "Office "+name+" open", msg)
	return nil
}
