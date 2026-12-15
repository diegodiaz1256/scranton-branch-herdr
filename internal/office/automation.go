package office

// The router's part in the automations (temps.go, archreq.go, sched.go and
// the task requests below), kept in two calls.

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// processRequests takes what agents asked the office for. Returns the temps
// started.
func processRequests(c *herdr.Client, h *hive.Hive, sbBin string) []string {
	h.KeepCancelled()
	ProcessTaskRequests(h)
	ProcessArchiveRequests(c, h)
	ProcessScheduleRequests(h, time.Now())
	if sbBin == "" {
		return nil
	}
	return ProcessTempRequests(c, h, sbBin)
}

// automate archives the temps that finished, runs the schedules that are
// due and keeps the office's clock going. It takes the archived ones out
// of live.
func automate(c *herdr.Client, h *hive.Hive, sbBin string, live map[string]herdr.Agent, now time.Time) {
	for _, n := range SweepTemps(c, h, live, now) {
		delete(live, n)
	}
	RunDue(c, h, sbBin, live, now)
	EnsureClock(c, h, sbBin)
	if TriggerStarter != nil {
		TriggerStarter(c, h, sbBin)
	}
}

// TriggerStarter starts the office's trigger listener (`sb trigger serve`,
// internal/trigger) when it has triggers on and none runs; set by the
// binary (this package cannot import that one).
var TriggerStarter func(c *herdr.Client, h *hive.Hive, sbBin string)

// taskRequest is agents/<id>/task-requests/*.json: cancel a card or a
// request, or replace it.
type taskRequest struct {
	ID      string `json:"id"`
	Reason  string `json:"reason,omitempty"`
	Replace string `json:"replace,omitempty"` // the new instructions
}

// ProcessTaskRequests cancels or supersedes what agents asked to.
func ProcessTaskRequests(h *hive.Hive) {
	for _, who := range h.Members() {
		requestsOf(h, who, taskDir, nil, func(r agentRequest) {
			var q taskRequest
			_ = json.Unmarshal(r.raw, &q) // unreadable: refused below, no such id
			var res hive.TaskResult
			var err error
			if strings.TrimSpace(q.Replace) != "" {
				res, err = h.SupersedeTask(q.ID, q.Replace, who)
			} else {
				res, err = h.CancelTask(q.ID, q.Reason, who)
			}
			if err != nil {
				r.end(false, "[task not changed] "+hive.Clean(orDefault(q.ID, r.file), 60), err.Error()+".")
				return
			}
			r.end(true, "[task "+TaskChange(res)+"] "+res.ID, TaskChangeText(res))
		})
	}
}

// TaskChange is what happened in one word.
func TaskChange(r hive.TaskResult) string {
	if r.NewID != "" {
		return "replaced"
	}
	return "cancelled"
}

// TaskChangeText says what happened and who heard it.
func TaskChangeText(r hive.TaskResult) string {
	s := r.ID + " was cancelled"
	if r.NewID != "" {
		s = r.ID + " was replaced by " + r.NewID
	}
	if len(r.Told) > 0 {
		return s + "; told: " + strings.Join(r.Told, ", ") + "."
	}
	return s + "; nobody had started on it."
}

// What the MCP tools of an agent that cannot reach the office's files write
// instead, for the router.

// FileTempRequest asks for a temp.
func FileTempRequest(h *hive.Hive, who string, job TempJob) error {
	return FileRequest(h, who, tempDir, orDefault(job.Name, firstWords(job.Objective, 40)), job)
}

// FileArchiveRequest asks to archive an agent.
func FileArchiveRequest(h *hive.Hive, who, name, reason string) error {
	return FileRequest(h, who, archiveDir, name, ArchiveRequest{ID: name, Reason: reason})
}

// FileScheduleRequest asks for a change of the schedules.
func FileScheduleRequest(h *hive.Hive, who string, q map[string]any) error {
	return FileRequest(h, who, scheduleDir, "schedule", q)
}

// FileTaskRequest asks to cancel or replace a task.
func FileTaskRequest(h *hive.Hive, who, id, replace, reason string) error {
	return FileRequest(h, who, taskDir, id, taskRequest{ID: id, Replace: replace, Reason: reason})
}

// ApplyScheduleRequest is a schedule request applied at once (the same
// fields and checks as the file).
func ApplyScheduleRequest(h *hive.Hive, who string, q map[string]any, now time.Time) (string, error) {
	if who != h.Office().Orchestrator {
		return "", errors.New("only the orchestrator manages the schedules; ask god")
	}
	var r scheduleRequest
	if err := json.Unmarshal(mustJSON(q), &r); err != nil {
		return "", err
	}
	return applySchedule(h, r, who, now)
}
