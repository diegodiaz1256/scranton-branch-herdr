package main

// The Office dashboard's keys outside the Agents view (Activity,
// Conversations, Tasks & Deliverables, the reader), the human's reply in a
// thread, the file viewer pane (sb view) and the $sb_doing sidebar token.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// dashEnv is what the view keys need from the running view.
type dashEnv struct {
	c         *herdr.Client
	h         *hive.Hive
	ask       func(string) (string, bool)
	setStatus func(string)
	dash      bool
	focus     func(name string) bool
}

func isUp(k string) bool   { return k == "k" || k == "\x1b[A" || k == "\x1bOA" }
func isDown(k string) bool { return k == "j" || k == "\x1b[B" || k == "\x1bOB" }

// focusRow focuses a live agent's pane; false (with a status) otherwise.
func focusRow(c *herdr.Client, r manageRow, setStatus func(string)) bool {
	if !r.Live {
		setStatus(r.Name + " is offline: r restarts it (resumed), m starts it with your message")
		return false
	}
	if err := c.Call("agent.focus", map[string]any{"target": orDefaultStr(r.Pane, r.Name)}, nil); err != nil {
		setStatus("focus: " + err.Error())
		return false
	}
	setStatus("focused " + r.Name)
	return true
}

// dashKey handles one key in the Activity, Conversations or Tasks view.
// true: the view should close (a focus from the popup).
func dashKey(v *dashView, k string, e dashEnv) bool {
	sel, n := &v.FeedSel, len(v.Feed)
	switch v.Tab {
	case tabConvs:
		sel, n = &v.ThreadSel, len(v.Threads)
	case tabTasks:
		sel, n = &v.TaskSel, len(v.Tasks)+len(v.Delivs)
	}
	switch {
	case isUp(k):
		*sel = max(*sel-1, 0)
		return false
	case isDown(k):
		*sel = min(*sel+1, max(n-1, 0))
		return false
	case k == "\x1b[5~":
		*sel = max(*sel-10, 0)
		return false
	case k == "\x1b[6~":
		*sel = min(*sel+10, max(n-1, 0))
		return false
	case k == "g":
		*sel = 0
		return false
	case k == "G":
		*sel = max(n-1, 0)
		return false
	}
	w := max(v.Width, 40) - 1
	switch v.Tab {
	case tabActivity:
		if *sel >= len(v.Feed) {
			return false
		}
		agent := v.Feed[*sel].Agent
		switch k {
		case "\r", "\n":
			return e.focus(agent) && !e.dash
		case "m":
			messageAgent(e, agent)
		}
	case tabConvs:
		if *sel >= len(v.Threads) {
			return false
		}
		t := v.Threads[*sel]
		switch k {
		case "\r", "\n":
			v.Reader = threadReader(t, w, time.Now())
			// Open at the newest message.
			v.Reader.Top = max(len(v.Reader.Lines)-(max(v.Height, 10)-6), 0)
		case "r":
			replyInThread(e.c, e.h, t, e.ask, e.setStatus)
		}
	case tabTasks:
		if *sel < len(v.Tasks) {
			if k == "\r" || k == "\n" {
				v.Reader = cardReader(v.Tasks[*sel], w)
			}
			return false
		}
		i := *sel - len(v.Tasks)
		if i >= len(v.Delivs) {
			return false
		}
		d := v.Delivs[i]
		switch k {
		case "\r", "\n":
			if isRich(d.Path) {
				e.setStatus(openSystem(d.Path))
				return false
			}
			if err := openViewer(e.c, d.Path); err != nil {
				e.setStatus("open: " + err.Error() + " · " + d.Path)
			} else {
				e.setStatus("opened " + d.Rel + " in a pane (q closes it)")
			}
		case "o":
			e.setStatus(openSystem(d.Path))
		case "d":
			if err := openViewer(e.c, filepath.Dir(d.Path)); err != nil {
				e.setStatus("open: " + err.Error())
			}
		}
	}
	return false
}

// messageAgent asks for a message and chats it to an agent.
func messageAgent(e dashEnv, name string) {
	text, ok := e.ask("Message to " + hive.Clean(name, 32) + " (Enter sends, Esc cancels):")
	if !ok {
		return
	}
	e.setStatus("sending to " + name + "…")
	go func() {
		res, err := office.Chat(e.c, e.h, name, text, func(n string) { e.setStatus(n + " is offline: starting it (resumed)…") })
		switch {
		case err != nil:
			e.setStatus("message: " + err.Error())
		case res.Delivered:
			e.setStatus("typed into " + name + "'s session")
		default:
			e.setStatus(name + " is busy: your message is typed in when it is idle")
		}
	}()
}

// readerKey scrolls the reader; Esc or q closes it. false: not handled.
func readerKey(v *dashView, k string, height int) bool {
	page := max(height-6, 1)
	r := v.Reader
	switch {
	case isUp(k):
		r.Top = max(r.Top-1, 0)
	case isDown(k):
		r.Top = min(r.Top+1, max(len(r.Lines)-page, 0))
	case k == "\x1b[5~" || k == "b":
		r.Top = max(r.Top-page, 0)
	case k == "\x1b[6~" || k == " ":
		r.Top = min(r.Top+page, max(len(r.Lines)-page, 0))
	case k == "g":
		r.Top = 0
	case k == "G":
		r.Top = max(len(r.Lines)-page, 0)
	case k == "\x1b" || k == "q" || k == "\x03":
		v.Reader = nil
	default:
		return false
	}
	return true
}

// replyTarget is who the human answers in a thread, and the message
// answered: the newest message not written by the human.
func replyTarget(t thread) (to string, m *hive.Message) {
	for i := len(t.Msgs) - 1; i >= 0; i-- {
		if t.Msgs[i].From != "human" {
			mm := t.Msgs[i]
			return mm.From, &mm
		}
	}
	if len(t.Msgs) > 0 {
		return t.Msgs[0].To, nil
	}
	return "", nil
}

// humanReply is the message the human's answer becomes: hive mail in the
// thread, an answer (inform) to a question, else a new request.
func humanReply(t thread, text string) (string, map[string]any) {
	to, m := replyTarget(t)
	if to == "" || to == "human" || to == "broadcast" {
		to = "god"
	}
	subject := t.Subject
	if !strings.HasPrefix(strings.ToLower(subject), "re:") {
		subject = "Re: " + subject
	}
	p := map[string]any{"to": to, "subject": hive.Clean(subject, 200), "body": text, "act": "request"}
	if !strings.HasPrefix(t.ID, "msg-") {
		p["conversation"] = t.ID
	}
	if m != nil {
		p["in_reply_to"] = m.ID
		if m.RequiresReply {
			p["act"] = "inform"
		}
	}
	return to, p
}

// replyInThread asks for the human's answer and sends it as hive mail in
// the thread, then routes at once (the recipient wakes).
func replyInThread(c *herdr.Client, h *hive.Hive, t thread, ask func(string) (string, bool), setStatus func(string)) {
	to, _ := replyTarget(t)
	text, ok := ask("Reply to " + hive.Clean(orDefaultStr(to, "god"), 32) + " in this thread (Enter sends, Esc cancels):")
	if !ok {
		return
	}
	to, p := humanReply(t, text)
	m := h.Send(p, "human", nil)
	setStatus("replied to " + to + " (" + m.Act + ")")
	go func() { _, _ = office.RouteAndWake(c, h) }()
}

// pushDoing sets each live agent's $sb_doing sidebar token to what it is
// doing (cleared when idle), only when it changed.
func pushDoing(c *herdr.Client, rows []manageRow, now map[string]agentNow, sent map[string]string) {
	for _, r := range rows {
		if !r.Live || r.Pane == "" {
			continue
		}
		d := ""
		if n := now[r.Name]; n.InTurn {
			d = hive.Clean(strings.TrimSpace(n.Tool+" "+n.Target), 40)
			if d == "" {
				d = "thinking"
			}
		}
		if prev, ok := sent[r.Name]; ok && prev == d {
			continue
		}
		var val any
		if d != "" {
			val = d
		}
		if c.ReportMetadata(r.Pane, map[string]any{"tokens": map[string]any{"sb_doing": val}}) == nil {
			sent[r.Name] = d
		}
	}
}

// paneTail is the last non-empty line of a pane's recent output.
func paneTail(c *herdr.Client, pane string) string {
	if pane == "" {
		return ""
	}
	var r struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
		Text string `json:"text"`
	}
	if c.CallTimeout("pane.read", map[string]any{"pane_id": pane, "source": "recent", "lines": 40, "strip_ansi": true}, &r, 2*time.Second) != nil {
		return ""
	}
	text := orDefaultStr(r.Read.Text, r.Text)
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		// Skip box drawing and prompt chrome.
		if l == "" || strings.Trim(l, "─━│┃╭╮╰╯┌┐└┘>❯ ") == "" {
			continue
		}
		return hive.Clean(l, 300)
	}
	return ""
}

// isRich: a file better opened with the system's app.
func isRich(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".html", ".htm", ".pdf", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".docx", ".xlsx", ".pptx":
		return true
	}
	return false
}

// openSystem opens a file with the desktop's app (wslview, explorer.exe,
// xdg-open, open), in the background. It returns the status line.
func openSystem(p string) string {
	try := func(name string, args ...string) bool {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
		cmd := exec.Command(name, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
		if cmd.Start() != nil {
			return false
		}
		go func() { _ = cmd.Wait() }()
		return true
	}
	switch {
	case runtime.GOOS == "darwin" && try("open", p):
		return "opened " + p
	case try("wslview", p):
		return "opened " + p + " (wslview)"
	}
	if _, err := exec.LookPath("explorer.exe"); err == nil {
		if out, err := exec.Command("wslpath", "-w", p).Output(); err == nil && try("explorer.exe", strings.TrimSpace(string(out))) {
			return "opened " + p + " (explorer.exe)"
		}
	}
	if (os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "") && try("xdg-open", p) {
		return "opened " + p + " (xdg-open)"
	}
	return "no desktop opener (wslview, explorer.exe, xdg-open): " + p
}

// openViewerTab opens the viewer on a file or folder in a tab of its own:
// the whole screen.
func openViewerTab(c *herdr.Client, p string) error {
	return openPluginTab(c, map[string]any{"plugin_id": pluginID(), "entrypoint": "viewer", "placement": "tab", "focus": true, "env": map[string]string{"SB_VIEW": p}}, "file")
}

// openEditor opens a file in the human's editor app: SB_EDITOR, else VS
// Code (code; in WSL it opens the file through its WSL extension), else
// Cursor. It returns the status line.
func openEditor(p string) string {
	cands := [][]string{{"code"}, {"cursor"}}
	if e := strings.Fields(os.Getenv("SB_EDITOR")); len(e) > 0 {
		cands = append([][]string{e}, cands...)
	}
	for _, e := range cands {
		if _, err := exec.LookPath(e[0]); err != nil {
			continue
		}
		cmd := exec.Command(e[0], append(e[1:], p)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
		if cmd.Start() != nil {
			continue
		}
		go func() { _ = cmd.Wait() }()
		return "opened " + p + " in " + filepath.Base(e[0])
	}
	return "no editor found (code, cursor): set SB_EDITOR to the command that opens a file"
}

// copyClipboard puts text on the desktop's clipboard: pbcopy (macOS),
// clip.exe (WSL, as UTF-16 so accents survive), wl-copy, xclip, xsel.
func copyClipboard(text string) error {
	type tool struct {
		argv []string
		in   []byte
	}
	tools := []tool{{[]string{"pbcopy"}, []byte(text)}}
	if _, err := exec.LookPath("clip.exe"); err == nil {
		tools = append(tools, tool{[]string{"clip.exe"}, utf16LE(text)})
	}
	tools = append(tools,
		tool{[]string{"wl-copy"}, []byte(text)},
		tool{[]string{"xclip", "-selection", "clipboard"}, []byte(text)},
		tool{[]string{"xsel", "--clipboard", "--input"}, []byte(text)})
	for _, t := range tools {
		if t.argv[0] == "pbcopy" && runtime.GOOS != "darwin" {
			continue
		}
		if t.argv[0] != "pbcopy" && t.argv[0] != "clip.exe" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			continue
		}
		if _, err := exec.LookPath(t.argv[0]); err != nil {
			continue
		}
		cmd := exec.Command(t.argv[0], t.argv[1:]...)
		cmd.Stdin = bytes.NewReader(t.in)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("no clipboard tool (clip.exe, pbcopy, wl-copy, xclip, xsel)")
}

// utf16LE is text as clip.exe reads it without mangling: UTF-16LE with a BOM.
func utf16LE(text string) []byte {
	out := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(text)) {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

// openViewer opens the viewer pane on a file or folder: a split beside
// the active pane, else a tab.
func openViewer(c *herdr.Client, p string) error {
	env := map[string]string{"SB_VIEW": p}
	err := c.Call("plugin.pane.open", map[string]any{"plugin_id": pluginID(), "entrypoint": "viewer", "placement": "split", "direction": "right", "focus": true, "env": env}, nil)
	if err != nil {
		err = openPluginTab(c, map[string]any{"plugin_id": pluginID(), "entrypoint": "viewer", "placement": "tab", "focus": true, "env": env}, "file")
	}
	return err
}

// cmdView is the viewer pane: a file in $PAGER (less), a folder's listing.
func cmdView(args []string) error {
	p := os.Getenv("SB_VIEW")
	if len(args) > 0 {
		p = args[0]
	}
	if p == "" {
		return errors.New("usage: sb view FILE|FOLDER")
	}
	st, err := os.Stat(p)
	if err != nil {
		return err
	}
	pager := orDefaultStr(os.Getenv("PAGER"), "less")
	if _, err := exec.LookPath(strings.Fields(pager)[0]); err != nil {
		pager = ""
	}
	var cmd *exec.Cmd
	if st.IsDir() {
		ents, _ := os.ReadDir(p)
		var b strings.Builder
		fmt.Fprintf(&b, "%s\n\n", p)
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		for _, e := range ents {
			info, err := e.Info()
			if err != nil {
				continue
			}
			kind := ""
			if e.IsDir() {
				kind = "/"
			}
			fmt.Fprintf(&b, "%8s  %s  %s%s\n", humanSize(info.Size()), info.ModTime().Format("2006-01-02 15:04"), hive.Clean(e.Name(), 200), kind)
		}
		if pager == "" {
			fmt.Print(b.String())
			return waitEnter()
		}
		f := strings.Fields(pager)
		cmd = exec.Command(f[0], f[1:]...)
		cmd.Stdin = strings.NewReader(b.String())
	} else {
		if pager == "" {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, l := range strings.Split(string(b), "\n") {
				fmt.Println(hive.Clean(l, 0))
			}
			return waitEnter()
		}
		f := strings.Fields(pager)
		cmd = exec.Command(f[0], append(f[1:], p)...)
		cmd.Stdin = os.Stdin
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func waitEnter() error {
	fmt.Print("\n(Enter closes)")
	var b [1]byte
	_, _ = os.Stdin.Read(b[:])
	return nil
}

// openDashboard opens Office: manage as a live dashboard in a tab of its
// own (it stays open; q closes it).
func openDashboard(c *herdr.Client, p pluginCtx) error {
	// One dashboard per workspace: a second Alt+D focuses the open one.
	if focusDashboard(c, p) {
		return nil
	}
	env := map[string]string{"SB_DASHBOARD": "1", "SB_CWD": p.cwd()}
	params := map[string]any{"plugin_id": pluginID(), "entrypoint": "dashboard", "placement": "tab", "focus": true, "env": env}
	if p.WorkspaceID != "" {
		env["SB_WORKSPACE"] = p.WorkspaceID
		params["workspace_id"] = p.WorkspaceID
	}
	err := openPluginTab(c, params, "office")
	if err != nil && p.WorkspaceID != "" {
		delete(params, "workspace_id")
		err = openPluginTab(c, params, "office")
	}
	return err
}

// focusDashboard goes to the workspace's open dashboard tab, if there is
// one. A client follows tab.focus and pane.focus; plugin.pane.focus alone
// does not move it.
func focusDashboard(c *herdr.Client, p pluginCtx) bool {
	panes, err := c.Panes(p.WorkspaceID)
	if err != nil {
		return false
	}
	for _, pn := range panes {
		if pn.Label == "Office dashboard" {
			if !c.PaneRuns(pn.PaneID, "manage", "--dashboard") {
				// A herdr restart brought its pane back as a bare shell.
				_ = c.PaneClose(pn.PaneID)
				continue
			}
			okTab := c.Call("tab.focus", map[string]any{"tab_id": pn.TabID}, nil) == nil
			okPane := c.Call("pane.focus", map[string]any{"pane_id": pn.PaneID}, nil) == nil
			okPlug := c.Call("plugin.pane.focus", map[string]any{"pane_id": pn.PaneID}, nil) == nil
			if okTab || okPane || okPlug {
				return true
			}
		}
	}
	return false
}

// openPluginTab opens a plugin pane in a tab of its own and takes the
// human there. herdr 0.9.5 focuses the new tab on the server only: an
// attached client stayed where it was, so nothing seemed to open and the
// dashboard's keys were typed into the agent's pane. tab.focus moves it.
func openPluginTab(c *herdr.Client, params map[string]any, label string) error {
	var r struct {
		PluginPane struct {
			Pane struct {
				TabID string `json:"tab_id"`
			} `json:"pane"`
		} `json:"plugin_pane"`
	}
	if err := c.Call("plugin.pane.open", params, &r); err != nil {
		return err
	}
	if id := r.PluginPane.Pane.TabID; id != "" {
		_ = c.Call("tab.rename", map[string]any{"tab_id": id, "label": label}, nil)
		_ = c.Call("tab.focus", map[string]any{"tab_id": id}, nil)
	}
	return nil
}

// openHireReview opens the hire-review popup (Office: manage on the waiting
// requests; it closes when none is left). Popups open over the active
// pane: SB_HIVE takes it to this office whatever the workspace. It
// takes focus (a popup without it cannot be answered); for its first
// moments it ignores keys, so text typed into the pane is no decision.
func openHireReview(c *herdr.Client, h *hive.Hive) error {
	env := map[string]string{"SB_HIRES": "1", "SB_HIVE": h.Root}
	return c.Call("plugin.pane.open", map[string]any{"plugin_id": pluginID(), "entrypoint": "hires", "focus": true, "env": env}, nil)
}
