package hive

import "time"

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

// ReadFloor is the floor as of the end of log.jsonl. The file starts at
// the last rotation's checkpoint, and within one process only the bytes
// appended since the previous call are read (logfile.go).
func (h *Hive) ReadFloor() Floor { return h.readFloorCached() }
