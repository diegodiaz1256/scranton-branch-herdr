package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/office"
)

const filed = "Filed. The office answers in your inbox at its next pass."

// automationTools are the agent's tools for temps, archive requests,
// schedules and task changes. An agent without a temp quota does not see
// the ones it may not use; the office checks every request again anyway.
func automationTools(c *herdr.Client, h *hive.Hive, self string, isGod bool) []mcp.Tool {
	tools := []mcp.Tool{{Name: "task_cancel", Description: "Cancel or replace work you asked for: " + map[bool]string{true: "a task card (its id in tasks.json) or a request (a message id)", false: "a request you sent (its message id)"}[isGod] + ". With replace, the new instructions take its place and go to the same agent as one message. Finished work is never taken back.",
		InputSchema: mcp.Obj([]string{"id"}, map[string]any{"id": mcp.Str("card id or message id"), "replace": mcp.Str("the new instructions, complete (optional: leave out to cancel)"), "reason": mcp.Str("why (optional)")}),
		Handler: func(a map[string]any) (string, error) {
			id, replace, reason := str(a, "id"), str(a, "replace"), str(a, "reason")
			if !h.CanRoute() {
				return filed, office.FileTaskRequest(h, self, id, replace, reason)
			}
			var res hive.TaskResult
			var err error
			if replace != "" {
				res, err = h.SupersedeTask(id, replace, self)
			} else {
				res, err = h.CancelTask(id, reason, self)
			}
			if err != nil {
				return "", err
			}
			_, _ = office.RouteAndWake(c, h)
			return office.TaskChangeText(res), nil
		}}}
	if !isGod && (h.Office().QuotaOf(self) == 0 || office.LoadTemp(h, self) != nil) {
		return tools
	}
	review := "The human reviews it"
	if isGod {
		review += " unless the office auto-approves hires"
	}
	tools = append(tools, mcp.Tool{Name: "temp_request", Description: "Ask for a temp: an agent hired for one job and archived when it reports done (its deliverables, mail and branch stay). " + review + "; it gets the job by mail and its done comes to your inbox. For a lasting specialist use hire_request.",
		InputSchema: mcp.Obj([]string{"objective"}, map[string]any{"objective": mcp.Str("the whole job, self-contained: what to do, where, and what to deliver"), "name": mcp.Str("short title (optional)"),
			"cwd": mcp.Str("absolute folder (optional; default: the office project, or yours)"), "kind": mcp.Str("engine (optional)"), "model": mcp.Str("model (optional)"),
			"isolate": mcp.Bool("its own git worktree and branch (default true in a repository)"), "token_cap": map[string]any{"type": "integer", "description": "stop it above this many tokens (optional)"}}),
		Handler: func(a map[string]any) (string, error) {
			job := office.TempJob{Objective: str(a, "objective"), Name: str(a, "name"), Cwd: str(a, "cwd"), Kind: str(a, "kind"), Model: str(a, "model")}
			if job.Objective == "" {
				return "", errors.New("objective is required: the whole job")
			}
			if v, ok := a["isolate"].(bool); ok {
				job.Isolate = &v
			}
			if v, ok := a["token_cap"].(float64); ok && v > 0 {
				job.TokenCap = int64(min(v, 1e12))
			}
			if err := office.FileTempRequest(h, self, job); err != nil {
				return "", err
			}
			if h.CanRoute() {
				_, _ = office.RouteAndWake(c, h)
			}
			return "Request filed. The answer ([temp started] or [temp refused]) comes to your inbox and wakes you, and later the temp's done. End your turn; do not ask again.", nil
		}})
	tools = append(tools, mcp.Tool{Name: "archive_request", Description: "Ask to let an agent go. A temp you started is archived at once. " + map[bool]string{true: "Anyone else waits for the human's approval.", false: "You may archive only your own temps."}[isGod],
		InputSchema: mcp.Obj([]string{"agent"}, map[string]any{"agent": mcp.Str("agent name"), "reason": mcp.Str("why, one line: the human reads it")}),
		Handler: func(a map[string]any) (string, error) {
			if err := office.FileArchiveRequest(h, self, str(a, "agent"), str(a, "reason")); err != nil {
				return "", err
			}
			if h.CanRoute() {
				_, _ = office.RouteAndWake(c, h)
			}
			return "Request filed. The answer comes to your inbox and wakes you; do not ask again.", nil
		}})
	if !isGod {
		return tools
	}
	return append(tools, mcp.Tool{Name: "schedule", Description: "The office's schedules: tasks or messages sent to an agent on a clock. op list shows them; create, update and delete change them. Give one of every, weekly, cron or at. At least 5 minutes between two runs; every run is spend.",
		InputSchema: mcp.Obj([]string{"op"}, map[string]any{"op": map[string]any{"type": "string", "enum": []string{"list", "create", "update", "delete"}}, "id": mcp.Str("which one (update, delete)"),
			"label": mcp.Str("short title"), "to": mcp.Str("agent name (default: you), temp (a new temp per run) or temp:<agent>"), "body": mcp.Str("what to ask for, self-contained"), "act": map[string]any{"type": "string", "enum": []string{"request", "inform"}},
			"every": mcp.Str("interval: 30m, 2h, 1d, 1w"), "weekly": mcp.Str("days and local time: \"mon,fri 09:00\", \"weekdays 09:00\", \"daily 18:00\""), "cron": mcp.Str("cron rule, local time: \"0 9 * * 1-5\""), "at": mcp.Str("once: \"2026-12-24 09:00\" or +2h"), "enabled": mcp.Bool("on or off")}),
		Handler: func(a map[string]any) (string, error) {
			if str(a, "op") == "list" {
				return office.ScheduleLines(h, time.Now()), nil
			}
			clean := map[string]any{}
			for _, k := range []string{"op", "id", "label", "to", "body", "act", "every", "weekly", "cron", "at"} {
				if v := str(a, k); v != "" {
					clean[k] = v
				}
			}
			if v, ok := a["enabled"].(bool); ok {
				clean["enabled"] = v
			}
			if !h.CanRoute() {
				return filed, office.FileScheduleRequest(h, self, clean)
			}
			msg, err := office.ApplyScheduleRequest(h, self, clean, time.Now())
			if err != nil {
				return "", err
			}
			office.EnsureClock(c, h, office.HireBin)
			return msg + "\n\n" + office.ScheduleLines(h, time.Now()), nil
		}})
}

// toolNames lists tools for the server's instructions.
func toolNames(tools []mcp.Tool) string {
	var n []string
	for _, t := range tools {
		n = append(n, t.Name)
	}
	return fmt.Sprintf(" and %s", strings.Join(n, ", "))
}
