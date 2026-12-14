package office

// Files an agent drops in its own folder to ask the office for something:
// spawn-requests/ (a temp), archive-requests/, schedule/ and
// task-requests/. Same handling as hires/: untrusted, read without
// following links, claimed by a rename so one router takes each, then filed
// in .done/ or .failed/, and the answer goes to the asker's inbox. WHO asks
// is the folder the file is in, never a field of the file.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// The request folders (the original app's names where it has one).
const (
	tempDir     = "spawn-requests"
	archiveDir  = "archive-requests"
	scheduleDir = "schedule"
	taskDir     = "task-requests"
)

// maxRequests per agent, folder and pass: a runaway agent cannot keep the
// router busy.
const maxRequests = 20

// agentRequest is one claimed request file.
type agentRequest struct {
	h             *hive.Hive
	who, kind     string
	file, claimed string
	raw           []byte
}

// requestsOf claims who's waiting files in a request folder. more: asked
// before each claim; false leaves the rest in the queue.
func requestsOf(h *hive.Hive, who, kind string, more func() bool, fn func(agentRequest)) {
	dir := filepath.Join(h.AgentDir(who), kind)
	ents, err := hive.ReadDirNoFollow(h.Root, dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range ents {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) > maxRequests {
		names = names[:maxRequests]
	}
	for _, f := range names {
		if more != nil && !more() {
			return
		}
		claim := filepath.Join(dir, ".claimed-"+f)
		if hive.RenameNoFollow(h.Root, filepath.Join(dir, f), claim) != nil {
			continue // another router took it
		}
		raw, _ := hive.ReadNoFollow(h.Root, claim)
		fn(agentRequest{h: h, who: who, kind: kind, file: f, claimed: claim, raw: raw})
	}
}

// end files the request and answers the asker ("" subject: no answer).
func (r agentRequest) end(ok bool, subject, body string) {
	sub := ".failed"
	if ok {
		sub = ".done"
	}
	if hive.RenameNoFollow(r.h.Root, r.claimed, filepath.Join(r.h.AgentDir(r.who), r.kind, sub, r.file)) != nil {
		_ = os.Remove(r.claimed)
	}
	if subject != "" {
		informSystem(r.h, r.who, subject, body)
	}
}

func informSystem(h *hive.Hive, to, subject, body string) {
	h.Send(map[string]any{"to": to, "act": "inform", "subject": subject, "body": body, "requires_reply": false}, "system", nil)
}

// FileRequest writes a request into the asker's own folder (the MCP tools).
func FileRequest(h *hive.Hive, who, kind, name string, v any) error {
	dir := filepath.Join(h.AgentDir(who), kind)
	if err := hive.SafeDir(h.Root, dir, true); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	name = strings.ReplaceAll(time.Now().UTC().Format("20060102T150405.000000"), ".", "-") + "-" + slug(name, 40) + ".json"
	return hive.WriteNoFollow(h.Root, filepath.Join(dir, name), append(b, '\n'), 0o644)
}

// slug is s as lowercase letters, digits and single dashes.
func slug(s string, n int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if b.Len() >= n {
			break
		}
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
