// Package herdr is a minimal client for the herdr socket API (protocol 22):
// newline-delimited JSON over a Unix socket, one request per line, plus
// long-lived event subscriptions.
package herdr

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

// Error is a herdr error response.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// IsCode reports whether err is a herdr error with this code.
func IsCode(err error, code string) bool {
	var he *Error
	return errors.As(err, &he) && he.Code == code
}

type response struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

// Client talks to one herdr server.
type Client struct {
	Socket  string
	Timeout time.Duration // per request, default 10s (agent waits add their own)
	seq     atomic.Int64
}

// SocketPath resolves the socket the way the herdr CLI does:
// HERDR_SOCKET_PATH, then HERDR_SESSION, then the default session.
func SocketPath() string {
	if p := os.Getenv("HERDR_SOCKET_PATH"); p != "" {
		return p
	}
	dir := configDir()
	if s := os.Getenv("HERDR_SESSION"); s != "" {
		return filepath.Join(dir, "sessions", s, "herdr.sock")
	}
	return filepath.Join(dir, "herdr.sock")
}

// SessionSocket is the socket of a named session.
func SessionSocket(name string) string {
	if name == "" || name == "default" {
		return filepath.Join(configDir(), "herdr.sock")
	}
	return filepath.Join(configDir(), "sessions", name, "herdr.sock")
}

func configDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "herdr")
}

// SessionName guesses the session a socket belongs to ("default" for the main one).
func SessionName(sock string) string {
	dir := filepath.Dir(sock)
	if filepath.Base(filepath.Dir(dir)) == "sessions" {
		return filepath.Base(dir)
	}
	return "default"
}

// ServerID identifies the running herdr server: its socket file's inode and
// change time. A restarted server makes a new socket, so a new identity.
// "" when there is no socket.
func (c *Client) ServerID() string {
	st, err := os.Stat(c.Socket)
	if err != nil {
		return ""
	}
	return serverID(st)
}

// New returns a client for the resolved socket.
func New() *Client { return &Client{Socket: SocketPath()} }

func (c *Client) nextID() string { return "sb-" + strconv.FormatInt(c.seq.Add(1), 10) }

// Call sends one request and decodes the result into out (may be nil).
func (c *Client) Call(method string, params any, out any) error {
	return c.CallTimeout(method, params, out, 0)
}

// CallTimeout is Call with an explicit timeout (0: the client default).
func (c *Client) CallTimeout(method string, params any, out any, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = c.Timeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
	}
	conn, err := net.DialTimeout("unix", c.Socket, 2*time.Second)
	if err != nil {
		return fmt.Errorf("herdr socket %s: %w", c.Socket, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if params == nil {
		params = map[string]any{}
	}
	id := c.nextID()
	line, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return err
	}
	r := bufio.NewReaderSize(conn, 1<<16)
	for {
		raw, err := r.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("herdr %s: %w", method, err)
		}
		var resp response
		if err := json.Unmarshal(raw, &resp); err != nil {
			return fmt.Errorf("herdr %s: bad response: %w", method, err)
		}
		if resp.ID != id && resp.ID != "" {
			continue
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	}
}

// Event is one pushed subscription event.
type Event struct {
	Type string          `json:"-"`
	Raw  json.RawMessage `json:"-"`
}

// Subscribe opens a subscription and calls fn for every pushed event until
// fn returns false, the connection closes or an error (events_lost) arrives.
func (c *Client) Subscribe(subs []map[string]any, fn func(Event) bool) error {
	conn, err := net.DialTimeout("unix", c.Socket, 2*time.Second)
	if err != nil {
		return fmt.Errorf("herdr socket %s: %w", c.Socket, err)
	}
	defer conn.Close()
	id := c.nextID()
	line, _ := json.Marshal(map[string]any{"id": id, "method": "events.subscribe", "params": map[string]any{"subscriptions": subs}})
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return err
	}
	r := bufio.NewReaderSize(conn, 1<<16)
	for {
		raw, err := r.ReadBytes('\n')
		if err != nil {
			return err
		}
		var head struct {
			ID     string          `json:"id"`
			Error  *Error          `json:"error"`
			Result json.RawMessage `json:"result"`
			Event  string          `json:"event"`
			Data   json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &head) != nil {
			continue
		}
		if head.Error != nil {
			return head.Error
		}
		if head.ID == id && head.Event == "" {
			continue // the acknowledgement
		}
		ev := Event{Type: head.Event, Raw: raw}
		if ev.Type == "" {
			var d struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(head.Data, &d)
			ev.Type = d.Type
		}
		if !fn(ev) {
			return nil
		}
	}
}
