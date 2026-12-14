package hive

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// What the stall check reads from log.jsonl: which requests nobody has
// answered yet, what each agent sent last, and when the floor last moved.

// OpenRequest is a request, query or proposal its recipient has not
// answered (no message from it with in_reply_to = this id).
type OpenRequest struct {
	ID, From, Owner, Act, Subject string
	At                            time.Time
}

// Sent is the last message an agent sent.
type Sent struct {
	ID, To, Act, Subject string
	At                   time.Time
}

// Floor is the log, read once.
type Floor struct {
	Open         []OpenRequest
	LastSent     map[string]Sent
	LastActivity time.Time // last routed message, wake, hire or stall nudge
}

type logEntry struct {
	Kind      string   `json:"kind"`
	ID        string   `json:"id"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Act       string   `json:"act"`
	Subject   string   `json:"subject"`
	InReplyTo string   `json:"in_reply_to"`
	Delivered []string `json:"delivered"`
	Ts        string   `json:"ts"`
}

// ReadFloor scans log.jsonl.
func (h *Hive) ReadFloor() Floor {
	f := Floor{LastSent: map[string]Sent{}}
	fh, err := os.Open(filepath.Join(h.Root, "log.jsonl"))
	if err != nil {
		return f
	}
	defer fh.Close()
	type key struct{ id, owner string }
	open := map[key]OpenRequest{}
	var order []key
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var e logEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, e.Ts)
		switch e.Kind {
		case "msg":
		case "cancelled": // a request taken back (tasks.go)
			delete(open, key{e.ID, e.To})
			continue
		case "wake", "hire", "stall":
			if at.After(f.LastActivity) {
				f.LastActivity = at
			}
			continue
		default:
			continue
		}
		if at.After(f.LastActivity) {
			f.LastActivity = at
		}
		f.LastSent[e.From] = Sent{ID: e.ID, To: e.To, Act: e.Act, Subject: e.Subject, At: at}
		if e.InReplyTo != "" {
			delete(open, key{e.InReplyTo, e.From})
		}
		if e.Act == "request" || e.Act == "query" || e.Act == "propose" {
			for _, d := range e.Delivered {
				if d == e.From {
					continue
				}
				k := key{e.ID, d}
				open[k] = OpenRequest{ID: e.ID, From: e.From, Owner: d, Act: e.Act, Subject: e.Subject, At: at}
				order = append(order, k)
			}
		}
	}
	for _, k := range order {
		if r, ok := open[k]; ok {
			f.Open = append(f.Open, r)
			delete(open, k) // once
		}
	}
	return f
}
