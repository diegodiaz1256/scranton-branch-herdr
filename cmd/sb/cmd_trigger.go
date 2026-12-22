package main

// sb trigger: inbound triggers (internal/trigger): webhooks, Slack, GitHub
// and Linear issues that become messages, task cards or temps.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/trigger"
)

const triggerUsage = `usage: sb trigger
  list
  add webhook [--auth token|hmac|github|gitlab] [common flags]
  add github  --repo OWNER/NAME --label LABEL [--every SECS] [--key-secret GH_TOKEN_NAME] [common flags]
  add gitlab  --repo GROUP/NAME --label LABEL [--host gitlab.example.com] [--every SECS] [--key-secret GITLAB_TOKEN_NAME] [common flags]
  add linear  --label LABEL [--team KEY] [--key-secret NAME (default LINEAR_API_KEY)] [common flags]
  add slack   [--app-secret NAME (default SLACK_APP_TOKEN)] [--bot-secret NAME (default SLACK_BOT_TOKEN)] [--channels C1,C2] [common flags]
      common: [--id ID] [--to AGENT|god|temp|temp:AGENT] [--make message|task|temp] [--template TEXT] [--note TEXT]
  show <id>            its URL and secret (webhook)
  on <id> | off <id> | rm <id>
  test <id> [JSON]     fire it now with a sample (or the given) payload
  history [<id>] [-n N]
  listen [ADDR]        the webhook listener's address (default 127.0.0.1:8787)`

func init() {
	register("trigger", "inbound triggers (webhook, Slack, GitHub, GitLab, Linear issues): list | add | show | on | off | rm | test | history | listen", cmdTrigger)
	office.TriggerStarter = func(c *herdr.Client, h *hive.Hive, bin string) { trigger.Ensure(c, h, bin) }
}

func cmdTrigger(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	trigger.HireBin = sbBin()
	now := time.Now()
	one := func() (string, error) {
		if len(args) < 1 {
			return "", errors.New(triggerUsage)
		}
		return args[0], nil
	}
	switch sub {
	case "list", "ls":
		fmt.Print(triggerListText(h, now))
		return nil
	case "add":
		t, err := parseTriggerAdd(args)
		if err != nil {
			return err
		}
		t, err = trigger.Add(h, t, now)
		if err != nil {
			return err
		}
		fmt.Println(triggerAddedText(h, t))
		trigger.Ensure(c, h, sbBin())
		return nil
	case "show":
		id, err := one()
		if err != nil {
			return err
		}
		t, err := trigger.Get(h, id)
		if err != nil {
			return err
		}
		fmt.Println(triggerShowText(h, t, true))
		return nil
	case "on", "off", "enable", "disable":
		id, err := one()
		if err != nil {
			return err
		}
		on := sub == "on" || sub == "enable"
		if err := trigger.Enable(h, id, on); err != nil {
			return err
		}
		fmt.Printf("%s %s\n", id, map[bool]string{true: "on", false: "off"}[on])
		if on {
			trigger.Ensure(c, h, sbBin())
		}
		return nil
	case "rm", "remove", "delete":
		id, err := one()
		if err != nil {
			return err
		}
		if err := trigger.Remove(h, id); err != nil {
			return err
		}
		fmt.Println(id + " removed")
		return nil
	case "test":
		id, err := one()
		if err != nil {
			return err
		}
		t, err := trigger.Get(h, id)
		if err != nil {
			return err
		}
		var payload []byte
		switch {
		case len(args) > 1 && args[1] == "-":
			payload, _ = io.ReadAll(io.LimitReader(os.Stdin, trigger.MaxBody))
		case len(args) > 1:
			payload = []byte(args[1])
		}
		res, err := triggerTest(c, h, t, payload, now)
		if err != nil {
			return err
		}
		fmt.Println(id + " fired: " + res.Text)
		return nil
	case "history":
		fs := flag.NewFlagSet("trigger history", flag.ContinueOnError)
		n := fs.Int("n", 30, "how many")
		words, err := parseMixed(fs, args)
		if err != nil {
			return err
		}
		id := ""
		if len(words) > 0 {
			id = words[0]
		}
		for _, e := range trigger.History(h, id, *n) {
			fmt.Println(historyLine(e))
		}
		return nil
	case "listen":
		if len(args) == 0 {
			fmt.Println(trigger.Load(h).ListenAddr())
			return nil
		}
		addr := args[0]
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("listen: host:port (127.0.0.1:8787): %v", err)
		}
		if err := trigger.SetListen(h, addr); err != nil {
			return err
		}
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			fmt.Println("warning: " + addr + " is reachable from other machines. Every webhook still needs its token or signature; a tunnel to 127.0.0.1 is safer.")
		}
		fmt.Println("webhooks on http://" + addr + " (the listener moves within a few seconds)")
		return nil
	case "serve": // internal: the listener (trigger.Ensure starts it)
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer cancel()
		return (&trigger.Server{C: c, H: h}).Run(ctx)
	}
	return errors.New(triggerUsage)
}

func parseTriggerAdd(args []string) (trigger.Trigger, error) {
	var t trigger.Trigger
	if len(args) == 0 {
		return t, errors.New(triggerUsage)
	}
	t.Kind = args[0]
	fs := flag.NewFlagSet("trigger add "+t.Kind, flag.ContinueOnError)
	fs.StringVar(&t.ID, "id", "", "the trigger's id (default: <kind>-<random>)")
	fs.StringVar(&t.To, "to", "", "agent, god, temp or temp:<agent> (default: the orchestrator)")
	fs.StringVar(&t.Make, "make", "", "message, task or temp (default: message; task for github, gitlab and linear)")
	fs.StringVar(&t.Template, "template", "", "the text, with {{field.path}} from the payload ({{_json}}: all of it)")
	fs.StringVar(&t.Note, "note", "", "a note for you")
	fs.StringVar(&t.Auth, "auth", "", "webhook: token, hmac, github, gitlab or bitbucket")
	fs.StringVar(&t.Repo, "repo", "", "github: owner/name; gitlab: group/name (subgroups too)")
	fs.StringVar(&t.Host, "host", "", "gitlab: the instance (default gitlab.com)")
	fs.StringVar(&t.Label, "label", "", "github, gitlab, linear: the label that fires it")
	fs.StringVar(&t.Team, "team", "", "linear: a team key")
	fs.IntVar(&t.Every, "every", 0, "github, gitlab, linear: seconds between polls (default 120)")
	fs.StringVar(&t.KeySecret, "key-secret", "", "github: a vault secret with a GH_TOKEN; gitlab: one with a GITLAB_TOKEN; linear: the vault secret with the API key")
	fs.StringVar(&t.AppSecret, "app-secret", "", "slack: the vault secret with the xapp- token")
	fs.StringVar(&t.BotSecret, "bot-secret", "", "slack: the vault secret with the xoxb- token")
	channels := fs.String("channels", "", "slack: only these channel ids, comma separated")
	words, err := parseMixed(fs, args[1:])
	if err != nil {
		return t, err
	}
	if len(words) > 0 {
		return t, fmt.Errorf("unexpected %q\n%s", words[0], triggerUsage)
	}
	for _, ch := range strings.Split(*channels, ",") {
		if ch = strings.TrimSpace(ch); ch != "" {
			t.Channels = append(t.Channels, ch)
		}
	}
	return t, nil
}

// triggerTest fires t now with a sample payload (or the given one).
func triggerTest(c *herdr.Client, h *hive.Hive, t trigger.Trigger, payload []byte, now time.Time) (trigger.Result, error) {
	fields := map[string]any{}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &fields); err != nil {
			return trigger.Result{}, fmt.Errorf("the payload is not a JSON object: %v", err)
		}
	} else {
		switch t.Kind {
		case trigger.KindGitHub:
			fields = map[string]any{"repo": t.Repo, "number": 0, "title": "Test issue", "url": "https://github.com/" + t.Repo + "/issues/0", "author": map[string]any{"login": "sb"}, "body": "A test fire from sb trigger test: nothing to do but answer that it arrived."}
		case trigger.KindGitLab:
			fields = map[string]any{"repo": t.Repo, "iid": 0, "title": "Test issue", "web_url": "https://" + t.Host + "/" + t.Repo + "/-/issues/0", "author": map[string]any{"username": "sb"}, "description": "A test fire from sb trigger test: nothing to do but answer that it arrived."}
		case trigger.KindLinear:
			fields = map[string]any{"identifier": "TEST-0", "title": "Test issue", "url": "https://linear.app", "description": "A test fire from sb trigger test: nothing to do but answer that it arrived."}
		case trigger.KindSlack:
			fields = map[string]any{"user": "the human", "text": "A test from sb trigger test: answer that it arrived."}
		default:
			fields = map[string]any{"test": true, "text": "A test fire from sb trigger test: nothing to do but answer that it arrived."}
		}
	}
	return trigger.FireAndRecord(c, h, t, trigger.Event{Title: "Test of trigger " + t.ID, Fields: fields, Source: "sb trigger test"}, now)
}

func historyLine(e trigger.Entry) string {
	mark := "ok "
	if !e.OK {
		mark = "-- "
	}
	return e.At.Local().Format("Jan 2 15:04:05") + "  " + mark + fmt.Sprintf("%-16s %-8s ", e.ID, e.Kind) + hive.Clean(e.Result, 160) + map[bool]string{true: "  (" + hive.Clean(e.Source, 60) + ")", false: ""}[e.Source != ""]
}

func triggerListText(h *hive.Hive, now time.Time) string {
	f := trigger.Load(h)
	var b strings.Builder
	running := "not running (it starts with the router while the office is open)"
	if trigger.Running(h) {
		running = "running"
	}
	if !f.NeedsServer() {
		running = "off (no trigger on)"
	}
	fmt.Fprintf(&b, "listener: %s · webhooks on http://%s\n\n", running, f.ListenAddr())
	if len(f.Triggers) == 0 {
		b.WriteString("no triggers: sb trigger add webhook|github|gitlab|linear|slack (sb trigger for the flags)\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%-18s %-8s %-4s %-14s %-8s %6s  %s\n", "ID", "KIND", "ON", "TO", "MAKES", "FIRES", "LAST")
	for _, t := range trigger.Sorted(f) {
		on := "no"
		if t.Enabled {
			on = "yes"
		}
		last := "-"
		if !t.LastFire.IsZero() {
			last = office.WhenText(t.LastFire, now) + " · " + hive.Clean(t.LastResult, 80)
		}
		fmt.Fprintf(&b, "%-18s %-8s %-4s %-14s %-8s %6d  %s\n", t.ID, t.Kind, on, hive.Clean(t.To, 14), t.Make, t.Fires, last)
	}
	return b.String()
}

// triggerShowText is one trigger in full; secrets only for the human's CLI.
func triggerShowText(h *hive.Hive, t trigger.Trigger, secrets bool) string {
	f := trigger.Load(h)
	lines := []string{
		"id       " + t.ID + " (" + t.Kind + ", " + map[bool]string{true: "on", false: "off"}[t.Enabled] + ")",
		"makes    " + t.Make + " for " + t.To,
	}
	switch t.Kind {
	case trigger.KindWebhook:
		u := t.URL(f.ListenAddr())
		if !secrets && t.Auth == trigger.AuthToken {
			u = strings.TrimSuffix(u, t.Token) + "<token: sb trigger show " + t.ID + ">"
		}
		lines = append(lines, "url      POST "+u, "auth     "+t.Auth)
		if t.Auth != trigger.AuthToken {
			sec := "<sb trigger show " + t.ID + ">"
			if secrets {
				sec = t.Secret
			}
			hdr := "X-SB-Signature: sha256=<hex HMAC-SHA256 of the body>"
			switch t.Auth {
			case trigger.AuthGitHub:
				hdr = "GitHub's webhook secret (X-Hub-Signature-256)"
			case trigger.AuthGitLab:
				hdr = "GitLab's webhook secret token (X-Gitlab-Token)"
			case trigger.AuthBitbucket:
				hdr = "Bitbucket Data Center's webhook secret (X-Hub-Signature)"
			}
			lines = append(lines, "secret   "+sec, "header   "+hdr)
		}
	case trigger.KindGitHub:
		lines = append(lines, "issues   open in "+t.Repo+" labelled \""+t.Label+"\", every "+t.EveryDur().String()+" (gh)")
		if t.KeySecret != "" {
			lines = append(lines, "token    GH_TOKEN from the vault secret "+t.KeySecret)
		}
	case trigger.KindGitLab:
		lines = append(lines, "issues   open in "+t.Host+"/"+t.Repo+" labelled \""+t.Label+"\", every "+t.EveryDur().String()+" (glab)")
		if t.KeySecret != "" {
			lines = append(lines, "token    GITLAB_TOKEN from the vault secret "+t.KeySecret)
		} else {
			lines = append(lines, "token    glab's own login for "+t.Host+" (glab auth login --hostname "+t.Host+")")
		}
	case trigger.KindLinear:
		team := "any team"
		if t.Team != "" {
			team = "team " + t.Team
		}
		lines = append(lines, "issues   open, labelled \""+t.Label+"\", "+team+", every "+t.EveryDur().String(), "key      the vault secret "+t.KeySecret)
	case trigger.KindSlack:
		lines = append(lines, "tokens   vault secrets "+t.AppSecret+" (xapp-, Socket Mode) and "+t.BotSecret+" (xoxb-)")
		if len(t.Channels) > 0 {
			lines = append(lines, "channels "+strings.Join(t.Channels, ", "))
		}
	}
	tpl := t.Template
	if tpl == "" {
		tpl = trigger.DefaultTemplate(t.Kind) + "  (default)"
	}
	lines = append(lines, "template "+strings.ReplaceAll(tpl, "\n", "\n         "))
	if t.Note != "" {
		lines = append(lines, "note     "+t.Note)
	}
	return strings.Join(lines, "\n")
}

func triggerAddedText(h *hive.Hive, t trigger.Trigger) string {
	s := "trigger " + t.ID + " added and on.\n" + triggerShowText(h, t, true)
	switch t.Kind {
	case trigger.KindWebhook:
		s += "\n\nThe listener binds to 127.0.0.1: to reach it from outside, use a tunnel (cloudflared, ngrok, tailscale funnel) to that port. Keep the URL and secret private."
	case trigger.KindSlack:
		s += "\n\nPut the tokens in the vault if they are not there: sb secret set " + t.AppSecret + " and sb secret set " + t.BotSecret + "."
	case trigger.KindGitLab:
		if t.KeySecret != "" {
			s += "\n\nPut the token in the vault if it is not there: sb secret set " + t.KeySecret + " (a GitLab token with the api scope)."
		}
	case trigger.KindLinear:
		s += "\n\nPut the key in the vault if it is not there: sb secret set " + t.KeySecret + "."
	}
	return s
}
