package main

// The Office dashboard's data: what each agent is doing now (its activity
// feed and the mail in log.jsonl), the conversations (hive mail grouped by
// conversation id), the task cards (tasks.json) and the deliverables
// (research/). Everything is read from small files: the tail of log.jsonl
// and of each feed, the mail folders (each message file parsed once and
// cached), tasks.json and a shallow walk of research/. Nothing here writes.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// logMsg is one routed message from log.jsonl.
type logMsg struct {
	At                                    time.Time
	ID, From, To, Act, Subject, InReplyTo string
	Delivered                             []string
}

// readLogMsgs returns the routed messages in the last 256 KiB of log.jsonl,
// oldest first.
func readLogMsgs(h *hive.Hive) []logMsg {
	b := logTail(h)
	var out []logMsg
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		var e struct {
			Kind, Ts, ID, From, To, Act, Subject string
			InReplyTo                            string   `json:"in_reply_to"`
			Delivered                            []string `json:"delivered"`
		}
		if json.Unmarshal(line, &e) != nil || e.Kind != "msg" {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, e.Ts)
		out = append(out, logMsg{At: at, ID: e.ID, From: e.From, To: e.To, Act: e.Act, Subject: e.Subject, InReplyTo: e.InReplyTo, Delivered: e.Delivered})
	}
	return out
}

// notesFrom is the human's latest notes (manageNotes) from parsed messages.
func notesFrom(msgs []logMsg, max int) []manageNote {
	var notes []manageNote
	for _, m := range msgs {
		if m.To != "human" {
			continue
		}
		notes = append(notes, manageNote{When: m.At.Local().Format("15:04"), From: m.From, Subject: m.Subject, ID: m.ID})
	}
	if len(notes) > max {
		notes = notes[len(notes)-max:]
	}
	return notes
}

// agentNow is what one agent is doing, for the roster and its detail.
type agentNow struct {
	InTurn    bool      // a prompt came in and no stop yet
	TurnStart time.Time // that prompt
	Tool      string    // the turn's latest tool call
	Target    string
	ToolAt    time.Time
	LastReply string // the last line of its last answer
	Denied    string // the turn's latest refusal
	LastOut   *logMsg
	LastIn    *logMsg
	Screen    string // pane tail, for engines without hooks
}

// nowFrom reads an agent's state from its feed (oldest first).
func nowFrom(evs []hive.Activity) agentNow {
	var n agentNow
	for _, e := range evs {
		switch e.Kind {
		case "prompt":
			n.InTurn, n.TurnStart, n.Tool, n.Target, n.Denied = true, e.Time(), "", "", ""
		case "tool":
			n.Tool, n.Target, n.ToolAt = e.Tool, e.Target, e.Time()
			if !n.InTurn {
				// A turn started without a prompt event (a wake, an engine
				// that reports no prompt): it runs since this tool call.
				n.InTurn, n.TurnStart = true, e.Time()
			}
		case "denied":
			n.Denied = e.Tool + ": " + e.Text
		case "stop":
			n.InTurn = false
			if e.Text != "" {
				n.LastReply = e.Text
			}
		case "start":
			n.InTurn = false
		}
	}
	return n
}

// doing is the short "what now" of a working agent: "Bash go test · 2m".
func (n agentNow) doing(now time.Time) string {
	if !n.InTurn {
		return ""
	}
	s := "thinking"
	if n.Tool != "" {
		s = strings.TrimSpace(n.Tool + " " + n.Target)
	}
	if !n.TurnStart.IsZero() {
		s += " · " + shortDur(now.Sub(n.TurnStart))
	}
	return s
}

// shortDur: 45s, 3m05s, 2h10m.
func shortDur(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// ago: "3m ago" (empty for a zero time).
func ago(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	return shortDur(now.Sub(t)) + " ago"
}

// feedItem is one Activity tab line: an agent event or a routed message.
type feedItem struct {
	At                  time.Time
	Agent, Kind, Detail string
}

// loadNow reads every member's feed and the log's mail: the per-agent
// state and the merged feed, newest first (at most max items).
func loadNow(h *hive.Hive, members []string, msgs []logMsg, max int) (map[string]agentNow, []feedItem) {
	now := map[string]agentNow{}
	var feed []feedItem
	for _, name := range members {
		evs := h.ReadActivity(name, 60)
		n := nowFrom(evs)
		now[name] = n
		for _, e := range evs {
			it := feedItem{At: e.Time(), Agent: name, Kind: e.Kind}
			switch e.Kind {
			case "prompt":
				it.Detail = "turn starts: " + e.Text
			case "tool":
				it.Detail = strings.TrimSpace(e.Tool + "  " + e.Target)
			case "denied":
				it.Detail = "refused " + e.Tool + ": " + e.Text
			case "stop":
				it.Detail = "turn ends"
				if e.Text != "" {
					it.Detail += ": " + e.Text
				}
			case "start":
				it.Detail = "session starts"
			}
			feed = append(feed, it)
		}
	}
	feed = append(feed, readLogRuns(h)...)
	for i := range msgs {
		m := &msgs[i]
		if n, ok := now[m.From]; ok {
			n.LastOut = m
			now[m.From] = n
		}
		to := map[string]bool{m.To: true}
		for _, d := range m.Delivered {
			to[d] = true
		}
		for t := range to {
			if n, ok := now[t]; ok && t != m.From {
				n.LastIn = m
				now[t] = n
			}
		}
		feed = append(feed, feedItem{At: m.At, Agent: m.From, Kind: "msg", Detail: fmt.Sprintf("→ %s %s: %s", m.To, m.Act, m.Subject)})
	}
	sort.SliceStable(feed, func(i, j int) bool { return feed[i].At.After(feed[j].At) })
	if len(feed) > max {
		feed = feed[:max]
	}
	return now, feed
}

// thread is one conversation.
type thread struct {
	ID       string
	Msgs     []hive.Message // oldest first
	Subject  string
	Starter  string
	Last     time.Time
	Status   string // open | answered | info
	WithUser bool   // the human wrote or was written to
}

// who is "a → b" for the thread's first message.
func (t thread) who() string {
	if len(t.Msgs) == 0 {
		return ""
	}
	return t.Msgs[0].From + " → " + t.Msgs[0].To
}

// mailCache keeps parsed message files by path (a message file never
// changes once written; it only moves to .done).
type mailCache struct {
	byPath map[string]hive.Message
}

// mailDirs: every inbox and its .done, the human's included.
func mailDirs(h *hive.Hive) []string {
	var dirs []string
	add := func(d string) { dirs = append(dirs, d, filepath.Join(d, ".done")) }
	for _, n := range h.Members() {
		add(filepath.Join(h.AgentDir(n), "inbox"))
	}
	add(filepath.Join(h.HumanDir(), "inbox"))
	return dirs
}

// threads reads the mail folders and groups the messages by conversation,
// newest thread first.
func (c *mailCache) threads(h *hive.Hive) []thread {
	if c.byPath == nil {
		c.byPath = map[string]hive.Message{}
	}
	seen := map[string]bool{}
	byID := map[string]hive.Message{}
	for _, dir := range mailDirs(h) {
		ents, err := hive.ReadDirNoFollow(h.Root, dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			seen[p] = true
			m, ok := c.byPath[p]
			if !ok {
				b, err := hive.ReadNoFollow(h.Root, p)
				if err != nil || json.Unmarshal(b, &m) != nil {
					continue
				}
				if m.ID == "" {
					m.ID = strings.TrimSuffix(e.Name(), ".json")
				}
				c.byPath[p] = m
			}
			byID[m.ID] = m
		}
	}
	for p := range c.byPath {
		if !seen[p] {
			delete(c.byPath, p)
		}
	}
	return groupThreads(byID)
}

// groupThreads groups messages by conversation (a message with no
// conversation id is its own thread).
func groupThreads(byID map[string]hive.Message) []thread {
	convs := map[string]*thread{}
	replied := map[string]bool{}
	for _, m := range byID {
		if m.InReplyTo != nil {
			replied[*m.InReplyTo] = true
		}
		key := m.Conversation
		if key == "" {
			key = "msg-" + m.ID
		}
		t := convs[key]
		if t == nil {
			t = &thread{ID: key}
			convs[key] = t
		}
		t.Msgs = append(t.Msgs, m)
	}
	out := make([]thread, 0, len(convs))
	for _, t := range convs {
		sort.SliceStable(t.Msgs, func(i, j int) bool { return t.Msgs[i].ID < t.Msgs[j].ID })
		first, last := t.Msgs[0], t.Msgs[len(t.Msgs)-1]
		t.Subject, t.Starter = first.Subject, first.From
		t.Last, _ = time.Parse(time.RFC3339Nano, last.CreatedAt)
		t.Status = "info"
		for _, m := range t.Msgs {
			if m.From == "human" || m.To == "human" || m.NeedsHuman {
				t.WithUser = true
			}
			if m.RequiresReply {
				if replied[m.ID] {
					if t.Status == "info" {
						t.Status = "answered"
					}
				} else {
					t.Status = "open"
				}
			}
		}
		out = append(out, *t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Last.Equal(out[j].Last) {
			return out[i].Last.After(out[j].Last)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// taskCard is one card of tasks.json (lenient: unknown fields are kept
// out, a missing status is "todo").
type taskCard struct {
	ID, Title, Status, Assignee, Priority, Deliverable string
	Raw                                                map[string]any
}

// taskOrder: the board's columns, in the order shown.
var taskOrder = map[string]int{"doing": 0, "in_progress": 0, "in-progress": 0, "blocked": 1, "todo": 2, "pending": 2, "backlog": 3, "done": 4, "cancelled": 5}

func loadTasks(h *hive.Hive) []taskCard {
	b, err := hive.ReadNoFollow(h.Root, filepath.Join(h.Root, "tasks.json"))
	if err != nil {
		return nil
	}
	var list []map[string]any
	if json.Unmarshal(b, &list) != nil {
		var wrap struct {
			Tasks []map[string]any `json:"tasks"`
		}
		if json.Unmarshal(b, &wrap) != nil {
			return nil
		}
		list = wrap.Tasks
	}
	str := func(m map[string]any, keys ...string) string {
		for _, k := range keys {
			switch v := m[k].(type) {
			case string:
				if v != "" {
					return v
				}
			case float64:
				return fmt.Sprint(v)
			}
		}
		return ""
	}
	var out []taskCard
	for _, m := range list {
		c := taskCard{ID: str(m, "id"), Title: str(m, "title", "name", "subject"), Status: strings.ToLower(str(m, "status", "state")),
			Assignee: str(m, "assignee", "owner", "agent"), Priority: str(m, "priority"), Deliverable: str(m, "deliverable"), Raw: m}
		if c.Status == "" {
			c.Status = "todo"
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return statusRank(out[i].Status) < statusRank(out[j].Status) })
	return out
}

func statusRank(s string) int {
	if r, ok := taskOrder[s]; ok {
		return r
	}
	return 3
}

// deliverable is one file under research/.
type deliverable struct {
	Rel     string // relative to research/
	Path    string
	ModTime time.Time
	Size    int64
}

// loadDeliverables walks research/ (three levels, no links, no hidden
// entries), newest first, at most max files.
func loadDeliverables(h *hive.Hive, max int) []deliverable {
	out := walkDeliverables(h, filepath.Join(h.Root, "research"), "", nil)
	// Agents that work in their own hive folder build things there (a
	// website, a report): list those too, by deliverable type only, so
	// sb's own files (inbox, memory.md, settings…) never show up.
	if ents, err := hive.ReadDirNoFollow(h.Root, filepath.Join(h.Root, "agents")); err == nil {
		for _, e := range ents {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			out = append(out, walkDeliverables(h, h.AgentDir(e.Name()), e.Name()+"/", isDeliverableFile)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	if len(out) > max {
		out = out[:max]
	}
	return out
}

// sbAgentFiles are what sb keeps in an agent's folder: never deliverables.
var sbAgentFiles = map[string]bool{"inbox": true, "outbox": true, "hires": true, "control": true, "node_modules": true}

// isDeliverableFile: the file types an agent hands to a human.
func isDeliverableFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm", ".pdf", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".csv", ".xlsx", ".docx", ".pptx", ".zip":
		return true
	}
	return false
}

// walkDeliverables lists regular files under root (three levels, no links,
// no hidden entries); keep filters by file name (nil: all). label prefixes
// the shown path.
func walkDeliverables(h *hive.Hive, root, label string, keep func(string) bool) []deliverable {
	var out []deliverable
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		ents, err := hive.ReadDirNoFollow(h.Root, dir)
		if err != nil {
			return
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") || (keep != nil && sbAgentFiles[e.Name()]) {
				continue
			}
			p := filepath.Join(dir, e.Name())
			switch {
			case e.IsDir() && depth < 3:
				walk(p, depth+1)
			case e.Type().IsRegular() && (keep == nil || keep(e.Name())):
				info, err := e.Info()
				if err != nil {
					continue
				}
				rel, _ := filepath.Rel(root, p)
				out = append(out, deliverable{Rel: label + rel, Path: p, ModTime: info.ModTime(), Size: info.Size()})
			}
		}
	}
	walk(root, 1)
	return out
}

// humanSize: 512B, 3.4K, 1.2M.
func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1fK", float64(n)/1024)
	}
	return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
}

// logTail is the last 256 KiB of log.jsonl.
func logTail(h *hive.Hive) []byte {
	f, err := os.Open(filepath.Join(h.Root, "log.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	const tail = 256 << 10
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, io.SeekStart)
	}
	b, _ := io.ReadAll(io.LimitReader(f, tail))
	return b
}

// readLogRuns: the runner events in log.jsonl (written by the gateway and
// the human's side, never by an agent), for the Activity feed. Never a
// secret: who, which runner, exit code, duration.
func readLogRuns(h *hive.Hive) []feedItem {
	var out []feedItem
	for _, line := range bytes.Split(logTail(h), []byte{'\n'}) {
		if !bytes.Contains(line, []byte(`"kind":"runner`)) {
			continue
		}
		var e struct {
			Kind, Ts, Agent, Runner, Sandbox string
			Exit                             int
			Ms                               int64
			Allow                            bool
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, e.Ts)
		it := feedItem{At: at, Agent: hive.Clean(e.Agent, 32), Kind: "runner"}
		r := hive.Clean(e.Runner, 40)
		switch e.Kind {
		case "runner":
			it.Detail = fmt.Sprintf("ran runner %s: exit %d in %s (sandbox %s)", r, e.Exit, shortDur(time.Duration(e.Ms)*time.Millisecond), orDefaultStr(e.Sandbox, "none"))
		case "runner-asked":
			it.Detail = "asks you to approve runner " + r
		case "runner-proposed":
			it.Detail = "proposes runner " + r
		case "runner-answer", "runner-proposal":
			it.Detail = map[bool]string{true: "you approved runner ", false: "you declined runner "}[e.Allow] + r
		default:
			continue
		}
		out = append(out, it)
	}
	return out
}
