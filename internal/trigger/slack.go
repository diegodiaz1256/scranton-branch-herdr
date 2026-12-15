package trigger

// Slack in Socket Mode (the original app's slack.ts and slack-trigger.cjs):
// no public URL. The app-level token (xapp-, scope connections:write)
// opens the socket; the bot token (xoxb-, scopes app_mentions:read,
// im:history, chat:write) posts back. Both live in the vault, read at the
// moment they are used, never written anywhere else.
//
// A mention of the bot in a channel, or a DM to it, becomes a request to
// the trigger's agent (or to the agent the text starts with: "jim: …" or
// "@jim …"). The bot answers in the thread at once ("sent to jim"), and
// every reply of the agent to that request is posted to the same thread
// (Sweep).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// SlackConn is a Socket Mode connection.
type SlackConn interface {
	Read() ([]byte, error)
	Write([]byte) error
	Close() error
}

// SlackAPI is what the trigger needs from Slack (a fake in tests).
type SlackAPI interface {
	Connect(ctx context.Context) (SlackConn, error)
	Post(channel, thread, text string) error
}

// SlackBase is Slack's Web API (tests point it elsewhere).
var SlackBase = "https://slack.com/api/"

// httpSlack is the real client.
type httpSlack struct {
	app, bot string
	client   *http.Client
}

// NewSlack is the real client with the trigger's tokens from the vault.
var NewSlack = func(h *hive.Hive, t Trigger) (SlackAPI, error) {
	app, err := SecretValue(h, t.AppSecret)
	if err != nil {
		return nil, err
	}
	bot, err := SecretValue(h, t.BotSecret)
	if err != nil {
		return nil, err
	}
	return &httpSlack{app: app, bot: bot, client: &http.Client{Timeout: 20 * time.Second}}, nil
}

func (s *httpSlack) call(ctx context.Context, method, token string, body any) (map[string]any, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, SlackBase+method, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("slack " + method + ": " + scrub(err.Error(), token))
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("slack %s: %s", method, resp.Status)
	}
	if ok, _ := out["ok"].(bool); !ok {
		e, _ := out["error"].(string)
		return out, fmt.Errorf("slack %s: %s", method, hive.Clean(e, 80))
	}
	return out, nil
}

func scrub(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	return s
}

func (s *httpSlack) Connect(ctx context.Context) (SlackConn, error) {
	out, err := s.call(ctx, "apps.connections.open", s.app, map[string]any{})
	if err != nil {
		return nil, err
	}
	u, _ := out["url"].(string)
	if !strings.HasPrefix(u, "wss://") {
		return nil, errors.New("slack: no socket URL")
	}
	return DialWS(u, 20*time.Second)
}

func (s *httpSlack) Post(channel, thread, text string) error {
	m := map[string]any{"channel": channel, "text": clip(text, 3500)}
	if thread != "" {
		m["thread_ts"] = thread
	}
	_, err := s.call(context.Background(), "chat.postMessage", s.bot, m)
	return err
}

// envelope is one Socket Mode message.
type envelope struct {
	Type       string `json:"type"`
	EnvelopeID string `json:"envelope_id"`
	Payload    struct {
		Event struct {
			Type        string `json:"type"`
			Subtype     string `json:"subtype"`
			Channel     string `json:"channel"`
			ChannelType string `json:"channel_type"`
			User        string `json:"user"`
			BotID       string `json:"bot_id"`
			Text        string `json:"text"`
			TS          string `json:"ts"`
			ThreadTS    string `json:"thread_ts"`
		} `json:"event"`
	} `json:"payload"`
}

var (
	mentionRe = regexp.MustCompile(`<@[A-Z0-9]+>`)
	leadRe    = regexp.MustCompile(`^@?([a-z0-9][a-z0-9_-]{0,39})[:,]?\s+`)
)

// SlackEvent turns one envelope into an event (ok false: not for us).
func SlackEvent(h *hive.Hive, t Trigger, raw []byte) (ev Event, ackID string, ok bool) {
	var e envelope
	if json.Unmarshal(raw, &e) != nil {
		return ev, "", false
	}
	ackID = e.EnvelopeID
	if e.Type != "events_api" {
		return ev, ackID, false
	}
	x := e.Payload.Event
	switch {
	case x.BotID != "" || x.Subtype != "":
		return ev, ackID, false // the bot's own posts, edits, joins
	case x.Type == "app_mention":
	case x.Type == "message" && x.ChannelType == "im":
	default:
		return ev, ackID, false
	}
	if len(t.Channels) > 0 && !containsStr(t.Channels, x.Channel) {
		return ev, ackID, false
	}
	text := strings.TrimSpace(mentionRe.ReplaceAllString(x.Text, ""))
	if text == "" {
		return ev, ackID, false
	}
	to := ""
	if m := leadRe.FindStringSubmatch(text); m != nil {
		if _, err := h.Role(m[1]); err == nil && t.Make != MakeTemp {
			to, text = m[1], strings.TrimSpace(text[len(m[0]):])
		}
	}
	thread := x.ThreadTS
	if thread == "" {
		thread = x.TS
	}
	first := strings.SplitN(text, "\n", 2)[0]
	ev = Event{
		Title:   "Slack: " + clip(first, 100),
		Fields:  map[string]any{"text": text, "user": "<@" + x.User + ">", "channel": x.Channel, "ts": x.TS},
		Source:  "slack " + x.Channel + "/" + x.TS,
		Ref:     "slack:" + x.Channel + "/" + x.TS,
		Channel: x.Channel, Thread: thread, To: to,
	}
	return ev, ackID, true
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// HandleSlack acks one envelope, fires what it asks and says so in the thread.
func HandleSlack(c *herdr.Client, h *hive.Hive, t Trigger, api SlackAPI, conn SlackConn, raw []byte, now time.Time) {
	ev, ack, ok := SlackEvent(h, t, raw)
	if ack != "" {
		b, _ := json.Marshal(map[string]string{"envelope_id": ack})
		_ = conn.Write(b) // within 3 seconds, before any work
	}
	if !ok {
		return
	}
	res, err := FireAndRecord(c, h, t, ev, now)
	switch {
	case err != nil:
		_ = api.Post(ev.Channel, ev.Thread, "Not sent to the office: "+err.Error())
	case res.Agent != "":
		_ = api.Post(ev.Channel, ev.Thread, "Sent to "+res.Agent+" ("+res.Text+"). Replies will follow in this thread.")
	}
}

// RunSlack keeps one trigger's socket open until ctx ends, reconnecting
// with a backoff.
func RunSlack(ctx context.Context, c *herdr.Client, h *hive.Hive, t Trigger, api SlackAPI, now func() time.Time) {
	back := time.Second
	for ctx.Err() == nil {
		conn, err := api.Connect(ctx)
		if err != nil {
			Record(h, Entry{At: now(), ID: t.ID, Kind: t.Kind, Source: "slack", Result: "socket: " + err.Error()})
			select {
			case <-ctx.Done():
				return
			case <-time.After(back):
			}
			back = min(back*2, 5*time.Minute)
			continue
		}
		back = time.Second
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				conn.Close()
			case <-done:
			}
		}()
		for {
			raw, err := conn.Read()
			if err != nil {
				break
			}
			var e envelope
			if json.Unmarshal(raw, &e) == nil && e.Type == "disconnect" {
				break // Slack asks for a new socket
			}
			HandleSlack(c, h, t, api, conn, raw, now())
		}
		close(done)
		conn.Close()
	}
}
