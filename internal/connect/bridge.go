package connect

// The bridge (`sb connector-exec <id>`): an agent's stdio MCP server that
// is only a pipe to the office's gateway. The agent's CLI starts it once
// and keeps it for the whole session (Claude Code does not start a stdio
// server again), so it outlives the gateway: when the connection drops, the
// calls in flight get an error at once, and the next call connects again,
// starting the gateway if it is down, with the session's handshake replayed.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// WakeGateway asks for the office's gateway to be started (set by the
// binary; nil in tests).
var WakeGateway func(h *hive.Hive)

type rpcHead struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func (m rpcHead) hasID() bool { return len(m.ID) > 0 && string(m.ID) != "null" }

type bridge struct {
	h         *hive.Hive
	agent, id string
	out       io.Writer

	mu      sync.Mutex // out, pending, conn
	pending map[string]json.RawMessage
	conn    net.Conn
	done    chan struct{} // closed when conn's reader ends

	initLine, readyLine []byte // the session's handshake, replayed on a new connection
}

// Bridge connects an agent's MCP client (in/out) to the gateway. It
// returns an error when the first connection is refused.
func Bridge(h *hive.Hive, agent, id string, in io.Reader, out io.Writer) error {
	b := &bridge{h: h, agent: agent, id: id, out: out, pending: map[string]json.RawMessage{}}
	conn, r, err := b.dial()
	if err != nil {
		return err
	}
	b.attach(conn, r)
	rd := bufio.NewReaderSize(in, 64<<10)
	for {
		line, err := rd.ReadBytes('\n')
		if l := bytes.TrimSpace(line); len(l) > 0 {
			b.send(append(l, '\n'))
		}
		if err != nil {
			break
		}
	}
	b.mu.Lock()
	conn, done := b.conn, b.done
	b.mu.Unlock()
	if conn == nil {
		return nil
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	<-done
	return nil
}

// dial connects and presents the token; one wake-up when nobody listens.
func (b *bridge) dial() (net.Conn, *bufio.Reader, error) { return dialGateway(b.h, b.agent, b.id) }

// dialGateway connects to the office's gateway as agent, for connector id.
func dialGateway(h *hive.Hive, agent, id string) (net.Conn, *bufio.Reader, error) {
	tok, err := os.ReadFile(office.AgentTokenPath(h, agent))
	if err != nil {
		return nil, nil, fmt.Errorf("no gateway token for %s (restart the agent): %v", agent, err)
	}
	conn, err := net.DialTimeout("unix", office.GatewaySocket(h), 3*time.Second)
	if err != nil && WakeGateway != nil {
		WakeGateway(h)
		for i := 0; i < 50 && err != nil; i++ {
			if conn, err = net.DialTimeout("unix", office.GatewaySocket(h), 3*time.Second); err != nil {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("the office's MCP gateway is not running (sb connectors sync starts it): %v", err)
	}
	cwd, _ := os.Getwd()
	writeLine(conn, hello{Token: strings.TrimSpace(string(tok)), Connector: id, Cwd: cwd})
	r := bufio.NewReaderSize(conn, 64<<10)
	_ = conn.SetReadDeadline(time.Now().Add(75 * time.Second)) // op read may ask the human
	line, err := r.ReadBytes('\n')
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("gateway: %v", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	var ack struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &ack) != nil || !ack.OK {
		conn.Close()
		return nil, nil, fmt.Errorf("gateway refused: %s", orStr(ack.Error, "no answer"))
	}
	return conn, r, nil
}

// attach makes conn the current connection and relays what it sends.
func (b *bridge) attach(conn net.Conn, r *bufio.Reader) {
	done := make(chan struct{})
	b.mu.Lock()
	b.conn, b.done = conn, done
	b.mu.Unlock()
	go func() {
		defer close(done)
		for {
			line, err := r.ReadBytes('\n')
			if len(bytes.TrimSpace(line)) > 0 && err == nil {
				var m rpcHead
				_ = json.Unmarshal(line, &m)
				b.mu.Lock()
				if m.Method == "" && m.hasID() {
					delete(b.pending, string(m.ID))
				}
				_, _ = b.out.Write(line)
				b.mu.Unlock()
			}
			if err != nil {
				break
			}
		}
		conn.Close()
		b.mu.Lock()
		defer b.mu.Unlock()
		b.conn = nil
		for k, id := range b.pending {
			delete(b.pending, k)
			writeLine(b.out, rpcErr(id, -32000, b.id+": the connection to its server was lost before it answered; try the call again"))
		}
	}()
}

// send passes one line on, connecting again first if it must.
func (b *bridge) send(line []byte) {
	var m rpcHead
	_ = json.Unmarshal(line, &m)
	isReq := m.Method != "" && m.hasID()
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		var err error
		if conn, err = b.reconnect(m.Method == "initialize"); err != nil {
			if isReq {
				b.mu.Lock()
				writeLine(b.out, rpcErr(m.ID, -32000, b.id+": "+err.Error()))
				b.mu.Unlock()
			}
			return
		}
	}
	switch m.Method {
	case "initialize":
		b.initLine = append([]byte{}, line...)
	case "notifications/initialized":
		b.readyLine = append([]byte{}, line...)
	}
	b.mu.Lock()
	gone := b.conn != conn
	if isReq && !gone {
		b.pending[string(m.ID)] = m.ID // the reader answers it if conn drops
	}
	b.mu.Unlock()
	if gone { // it dropped just now: once more
		b.send(line)
		return
	}
	_, _ = conn.Write(line)
}

// reconnect opens a new connection and replays the handshake on it.
func (b *bridge) reconnect(fresh bool) (net.Conn, error) {
	conn, r, err := b.dial()
	if err != nil {
		return nil, err
	}
	if !fresh && b.initLine != nil {
		var want, got rpcHead
		_ = json.Unmarshal(b.initLine, &want)
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second)) // npx/uvx start slowly
		_, _ = conn.Write(b.initLine)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				conn.Close()
				return nil, errors.New("its server did not start again")
			}
			got = rpcHead{}
			if json.Unmarshal(line, &got) == nil && got.Method == "" && bytes.Equal(got.ID, want.ID) {
				break
			}
		}
		_ = conn.SetReadDeadline(time.Time{})
		if b.readyLine != nil {
			_, _ = conn.Write(b.readyLine)
		}
	}
	b.attach(conn, r)
	return conn, nil
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
