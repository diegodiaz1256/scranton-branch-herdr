package main

// Office: manage. One large herdr popup, keyboard driven, refreshed every
// second: the roster (god first) and the latest notes for the human, with
// the per-agent actions of the original app's Agents page (focus, message,
// inbox, restart and continue, fire) and the office-wide ones (hire,
// orchestrator, memory, connectors, stop all). Every string an agent could
// have written goes through hive.Clean before it reaches the terminal.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerManageCmds() {
	register("manage", "Office: manage (the popup view: roster, notes and per-agent actions)", cmdManage)
}

// manageRow is one roster line.
type manageRow struct {
	Name, Role, Engine, State, Task, Sandbox, Pane string
	Unread, Queued                                 int
	God, Live                                      bool
}

// manageNote is one recent message for the human.
type manageNote struct {
	When, From, Subject string
}

func manageRows(c *herdr.Client, h *hive.Hive) []manageRow {
	live := map[string]herdr.Agent{}
	if as, err := c.Agents(); err == nil {
		for _, a := range as {
			if a.Name != "" && office.Ours(h, a) {
				live[a.Name] = a
			}
		}
	}
	tasks := office.CurrentTasks(h)
	god := h.Office().Orchestrator
	var rows []manageRow
	for _, n := range h.Members() {
		r, err := h.Role(n)
		if err != nil {
			continue
		}
		row := manageRow{Name: n, Role: r.Role, Engine: r.Kind, State: "offline", Task: tasks[n], Sandbox: r.Sandbox,
			Unread: len(h.Pending(n)), Queued: h.ChatQueued(n), God: n == god}
		if s, err := office.LoadSpec(h, n); err == nil && s.Opts.Model != "" {
			row.Engine += "/" + s.Opts.Model
		}
		if a, ok := live[n]; ok {
			row.State, row.Pane, row.Live = a.Status, a.PaneID, true
		}
		if row.God {
			rows = append([]manageRow{row}, rows...)
		} else {
			rows = append(rows, row)
		}
	}
	return rows
}

// manageNotes reads the newest messages addressed to the human from the
// tail of log.jsonl.
func manageNotes(h *hive.Hive, max int) []manageNote {
	f, err := os.Open(filepath.Join(h.Root, "log.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	const tail = 256 << 10
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	var notes []manageNote
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		var e struct {
			Kind, Ts, From, To, Subject string
		}
		if json.Unmarshal(line, &e) != nil || e.Kind != "msg" || e.To != "human" {
			continue
		}
		when := e.Ts
		if len(when) >= 16 {
			when = when[11:16]
		}
		notes = append(notes, manageNote{When: when, From: e.From, Subject: e.Subject})
	}
	if len(notes) > max {
		notes = notes[len(notes)-max:]
	}
	return notes
}

// pad cuts or pads s to n display cells (runes; agent text is cleaned).
func pad(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) > n {
		r := []rune(s)
		if n == 1 {
			return string(r[:1])
		}
		return string(r[:n-1]) + "…"
	}
	return s + strings.Repeat(" ", n-utf8.RuneCountInString(s))
}

var manageHelp = [2]string{
	"↑↓ select · Enter focus pane · m message (chat) · i inbox · r restart/resume · f fire",
	"a hire · o orchestrator · O switch office · s memory · c connectors · x stop all · q/Esc close",
}

const hireHelp = "y approve · n reject · e edit role/engine/folder · Y approve all"

// renderManage draws the whole view. Pure: no I/O, so it is tested. The
// selection runs over the waiting hire requests first, then the roster.
func renderManage(session string, hires []office.PendingHire, rows []manageRow, notes []manageNote, humanUnread, sel, width, height int, status string) string {
	if width < 60 {
		width = 60
	}
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\x1b[K\r\n") }
	line(fmt.Sprintf("\x1b[1mScranton Branch · Office %s\x1b[0m  ·  %d agent(s)  ·  your inbox %d", hive.Clean(session, 24), len(rows), humanUnread))
	line("")
	used := 2
	if len(hires) > 0 {
		line(fmt.Sprintf("\x1b[1;33mHire requests (%d)\x1b[0m  \x1b[2m%s\x1b[0m", len(hires), hireHelp))
		for i, p := range hires {
			engine := orDefaultStr(p.Kind, "claude")
			if p.Model != "" {
				engine += "/" + p.Model
			}
			cells := col(hive.Clean(p.Name, 32), 13) + col(hive.Clean(orDefaultStr(p.Role, "agent"), 60), 25) + col(hive.Clean(engine, 40), 15) +
				col("from "+hive.Clean(p.From, 32), 15) + pad(hive.Clean(orDefaultStr(p.Cwd, "(office project)"), 200), width-70)
			if i == sel {
				line("\x1b[7m▶ " + cells + "\x1b[0m")
			} else {
				line("  " + cells)
			}
		}
		line("")
		used += len(hires) + 2
	}
	taskW := width - (2 + 13 + 15 + 15 + 9 + 7 + 15)
	line("\x1b[2m  " + col("AGENT", 13) + col("ROLE", 15) + col("ENGINE", 15) + col("STATE", 9) + col("UNREAD", 7) + col("SANDBOX", 15) + pad("TASK", taskW) + "\x1b[0m")
	if len(rows) == 0 {
		line("  (no agents yet: o starts the orchestrator, a hires an agent)")
		used++
	}
	for i, r := range rows {
		name := hive.Clean(r.Name, 32)
		if r.God {
			name += " ★"
		}
		unread := fmt.Sprint(r.Unread)
		if r.Queued > 0 {
			unread += fmt.Sprintf("+%dq", r.Queued)
		}
		state := hive.Clean(r.State, 12)
		color := ""
		switch state {
		case "offline":
			color = "\x1b[2m"
		case "working":
			color = "\x1b[33m"
		case "blocked":
			color = "\x1b[31m"
		case "idle", "done":
			color = "\x1b[32m"
		}
		cells := col(name, 13) + col(hive.Clean(r.Role, 40), 15) + col(hive.Clean(r.Engine, 40), 15) + color + col(state, 9) + "\x1b[0m"
		mine := i+len(hires) == sel
		if mine {
			cells = strings.ReplaceAll(cells, "\x1b[0m", "\x1b[0m\x1b[7m")
		}
		rest := col(unread, 7) + col(hive.Clean(r.Sandbox, 16), 15) + pad(hive.Clean(r.Task, 120), taskW)
		if mine {
			line("\x1b[7m▶ " + cells + rest + "\x1b[0m")
		} else {
			line("  " + cells + rest)
		}
	}
	line("")
	line("\x1b[1mLatest for you\x1b[0m")
	if len(notes) == 0 {
		line("  (nothing yet; the agents answer your chat in their own pane)")
	}
	for i := len(notes) - 1; i >= 0; i-- {
		n := notes[i]
		line("  \x1b[2m" + pad(hive.Clean(n.When, 5), 6) + "\x1b[0m" + pad(hive.Clean(n.From, 32)+":", 13) + pad(hive.Clean(n.Subject, 200), width-21))
	}
	used += 4 + len(rows) + max(len(notes), 1)
	for ; used < height-4; used++ {
		line("")
	}
	line("")
	line(pad(hive.Clean(status, 300), width))
	line("\x1b[2m" + pad(manageHelp[0], width) + "\x1b[0m")
	b.WriteString("\x1b[2m" + pad(manageHelp[1], width) + "\x1b[0m\x1b[K")
	return b.String()
}

func orDefaultStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// keyReader reads raw key chunks from fd 0 with a timeout (poll), so the
// view can refresh between keys and hand stdin to a sub-dialog cleanly.
func readKey(timeout time.Duration) string {
	fds := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
	n, err := unix.Poll(fds, int(timeout/time.Millisecond))
	if err != nil || n == 0 {
		return ""
	}
	var buf [256]byte
	k, _ := os.Stdin.Read(buf[:])
	return string(buf[:k])
}

// readLineRaw edits one line at the bottom of the screen in raw mode.
// Enter returns it; Esc or Ctrl-C cancels.
func readLineRaw(prompt string, height int) (string, bool) {
	var r []rune
	draw := func() {
		fmt.Printf("\x1b[%d;1H\x1b[K\x1b[1m%s\x1b[0m %s\x1b[?25h", height-1, prompt, string(r))
	}
	draw()
	defer fmt.Print("\x1b[?25l")
	for {
		k := readKey(time.Hour)
		k = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "").Replace(k)
		switch {
		case k == "":
			continue
		case k == "\x1b" || k == "\x03":
			return "", false
		case strings.HasPrefix(k, "\x1b"):
			continue // arrows and other sequences
		}
		for _, c := range k {
			switch {
			case c == '\r' || c == '\n':
				s := strings.TrimSpace(string(r))
				return s, s != ""
			case c == 0x7f || c == 0x08:
				if len(r) > 0 {
					r = r[:len(r)-1]
				}
			case c == 0x15:
				r = nil
			case c >= 0x20:
				r = append(r, c)
			}
		}
		draw()
	}
}

func cmdManage(args []string) error {
	c, h, err := openHive()
	if errors.Is(err, hive.ErrNoOffice) && term.IsTerminal(0) {
		// No office for this workspace: pick one first.
		if !officePicker(c, bufio.NewReader(os.Stdin), os.Getenv("SB_WORKSPACE"), os.Getenv("SB_CWD"), "") {
			return nil
		}
		c, h, err = openHive()
	}
	if err != nil {
		return err
	}
	if !term.IsTerminal(0) {
		// No terminal (a pipe, a test): print one frame and exit.
		fmt.Print(renderManage(h.Name(), office.PendingHires(h), manageRows(c, h), manageNotes(h, 5), len(h.Pending("human")), 0, 120, 20, ""))
		fmt.Println()
		return nil
	}
	p := pluginCtx{FocusedPaneCwd: os.Getenv("SB_CWD"), WorkspaceID: os.Getenv("SB_WORKSPACE")}
	if p.FocusedPaneCwd == "" {
		p = readPluginCtx()
	}
	old, err := term.MakeRaw(0)
	if err != nil {
		return err
	}
	raw := true
	// The view lives on the alternate screen for its whole life; a dialog
	// only switches the terminal back to cooked mode on a cleared screen.
	cooked := func() {
		if raw {
			_ = term.Restore(0, old)
			raw = false
		}
		fmt.Print("\x1b[?25h\x1b[H\x1b[2J")
	}
	rawAgain := func() {
		if !raw {
			old, _ = term.MakeRaw(0)
			raw = true
		}
		fmt.Print("\x1b[?25l\x1b[H\x1b[2J")
	}
	fmt.Print("\x1b[?1049h")
	rawAgain()
	defer func() {
		cooked()
		fmt.Print("\x1b[?1049l")
	}()

	var mu sync.Mutex
	status := "ready"
	setStatus := func(s string) { mu.Lock(); status = s; mu.Unlock() }
	getStatus := func() string { mu.Lock(); defer mu.Unlock(); return status }
	session := h.Name()
	sel := 0
	var rows []manageRow
	var hires []office.PendingHire
	// sub runs an interactive dialog in cooked mode on a clean screen.
	sub := func(fn func(in *bufio.Reader)) {
		cooked()
		fn(bufio.NewReader(os.Stdin))
		rawAgain()
	}
	selected := func() *manageRow {
		if i := sel - len(hires); i >= 0 && i < len(rows) {
			r := rows[i]
			return &r
		}
		return nil
	}
	selectedHire := func() *office.PendingHire {
		if sel >= 0 && sel < len(hires) {
			p := hires[sel]
			return &p
		}
		return nil
	}
	confirm := func(q string, height int) bool {
		l, ok := readLineRaw(q+" Type y and Enter:", height)
		return ok && strings.EqualFold(l, "y")
	}
	// After a decision, route at once: the requester's answer wakes it.
	approveNow := func(name string) {
		setStatus("approving " + name + "…")
		res, err := office.ApproveHire(c, h, name, sbBin())
		if err != nil {
			setStatus("approve " + name + ": " + err.Error() + " (still waiting: e edits it, n rejects it)")
			return
		}
		_, _ = office.RouteAndWake(c, h)
		setStatus(fmt.Sprintf("%s hired: pane %s, %s, sandbox %s", name, res.Pane, res.Status, res.Sandbox))
	}
	approve := func(names ...string) {
		go func() {
			for _, n := range names {
				approveNow(n)
			}
		}()
	}
	for {
		hires = office.PendingHires(h)
		rows = manageRows(c, h)
		if sel >= len(hires)+len(rows) {
			sel = len(hires) + len(rows) - 1
		}
		if sel < 0 {
			sel = 0
		}
		w, ht, err := term.GetSize(0)
		if err != nil {
			w, ht = 100, 30
		}
		fmt.Print("\x1b[H" + renderManage(session, hires, rows, manageNotes(h, 5), len(h.Pending("human")), sel, w, ht, getStatus()) + "\x1b[J")
		k := readKey(time.Second)
		if k == "" {
			continue
		}
		if ph := selectedHire(); ph != nil {
			name := ph.Name
			handled := true
			switch k {
			case "y":
				approve(name)
			case "Y":
				if confirm(fmt.Sprintf("Approve all %d hire request(s)?", len(hires)), ht) {
					var names []string
					for _, p := range hires {
						names = append(names, p.Name)
					}
					approve(names...)
				}
			case "n":
				reason, ok := readLineRaw("Reject "+hive.Clean(name, 32)+": reason for the requester (optional), Enter rejects, Esc cancels:", ht)
				if !ok && reason == "" {
					// Esc cancels; an empty Enter rejects with no reason.
					if !confirm("Reject "+hive.Clean(name, 32)+" with no reason?", ht) {
						continue
					}
				}
				if err := office.RejectHire(h, name, reason); err != nil {
					setStatus("reject: " + err.Error())
				} else {
					_, _ = office.RouteAndWake(c, h)
					setStatus(name + " rejected; " + hive.Clean(ph.From, 32) + " was told")
				}
			case "e":
				role, _ := readLineRaw("Role ["+hive.Clean(orDefaultStr(ph.Role, "agent"), 60)+"] (Enter keeps):", ht)
				kind, _ := readLineRaw("Engine ["+hive.Clean(orDefaultStr(ph.Kind, "claude"), 32)+"] (Enter keeps):", ht)
				cwd, _ := readLineRaw("Folder ["+hive.Clean(orDefaultStr(ph.Cwd, "office project"), 120)+"] (Enter keeps):", ht)
				if _, err := office.EditHire(h, name, role, kind, cwd); err != nil {
					setStatus("edit: " + err.Error())
				} else {
					setStatus(name + " updated: y approves it")
				}
			default:
				handled = false
			}
			if handled {
				continue
			}
		}
		r := selected()
		need := func() bool {
			if r == nil {
				setStatus("no agent selected")
				return false
			}
			return true
		}
		switch k {
		case "q", "\x1b", "\x03":
			return nil
		case "\x1b[A", "\x1bOA", "k":
			if sel > 0 {
				sel--
			}
		case "\x1b[B", "\x1bOB", "j":
			if sel < len(hires)+len(rows)-1 {
				sel++
			}
		case "\r", "\n":
			if !need() {
				continue
			}
			if !r.Live {
				setStatus(r.Name + " is offline: r restarts it (resumed), m starts it with your message")
				continue
			}
			if err := c.Call("agent.focus", map[string]any{"target": r.Name}, nil); err != nil {
				setStatus("focus: " + err.Error())
				continue
			}
			return nil
		case "m":
			if !need() {
				continue
			}
			text, ok := readLineRaw("Message to "+hive.Clean(r.Name, 32)+" (Enter sends, Esc cancels):", ht)
			if !ok {
				continue
			}
			name := r.Name
			setStatus("sending to " + name + "…")
			go func() {
				res, err := office.Chat(c, h, name, text, func(n string) { setStatus(n + " is offline: starting it (resumed)…") })
				switch {
				case err != nil:
					setStatus("message: " + err.Error())
				case res.Delivered:
					setStatus("typed into " + name + "'s session; it answers there (Enter focuses it)")
				default:
					setStatus(name + " is busy: your message is typed in when it is idle")
				}
			}()
		case "i":
			if !need() {
				continue
			}
			name := r.Name
			sub(func(in *bufio.Reader) { _ = inboxPopup(h, name, in) })
		case "r":
			if !need() {
				continue
			}
			name := r.Name
			if !r.Live {
				setStatus("restarting " + name + " (resumed)…")
				go func() {
					res, err := office.Restart(c, h, name, 60*time.Second)
					if err != nil {
						setStatus("restart: " + err.Error())
						return
					}
					msg := name + " is back in pane " + res.Pane + ", session resumed"
					if res.Note != "" {
						msg += " (" + res.Note + ")"
					}
					setStatus(msg)
				}()
				continue
			}
			if _, err := office.LoadSpec(h, name); err != nil {
				setStatus(name + " is not supervised: type /exit in its pane, then r here")
				continue
			}
			if r.State != "idle" && r.State != "done" {
				setStatus(name + " is " + r.State + ": restart it when it is idle")
				continue
			}
			if !confirm("Restart "+hive.Clean(name, 32)+" and continue its session?", ht) {
				continue
			}
			// Its supervisor ends the CLI (any engine) and starts it again, resumed.
			if err := office.Recycle(h, name); err != nil {
				setStatus("restart: " + err.Error())
			} else {
				setStatus(name + " is restarting, resuming its session")
			}
		case "f":
			if !need() {
				continue
			}
			if !confirm("Fire "+hive.Clean(r.Name, 32)+"? Closes its pane and archives its folder.", ht) {
				continue
			}
			if dst, err := office.Fire(c, h, r.Name); err != nil {
				setStatus("fire: " + err.Error())
			} else {
				setStatus(r.Name + " fired, archived in " + dst)
			}
		case "x":
			if !confirm("Stop every hive agent? Panes close; folders, mail and memory stay.", ht) {
				continue
			}
			if stopped, err := office.StopAll(c, h); err != nil {
				setStatus("stop all: " + err.Error())
			} else {
				setStatus(fmt.Sprintf("stopped %d agent(s): %s", len(stopped), strings.Join(stopped, ", ")))
			}
		case "a":
			sub(func(*bufio.Reader) { _ = interactiveHire() })
		case "o":
			setStatus("starting the orchestrator…")
			go func() {
				if err := runAction(c, h, "orchestrator", p); err != nil {
					setStatus("orchestrator: " + err.Error())
				} else {
					setStatus("orchestrator is up")
				}
			}()
		case "O":
			ws := p.WorkspaceID
			sub(func(in *bufio.Reader) { officePicker(c, in, ws, p.cwd(), "") })
			if c2, h2, err := openHive(); err == nil {
				c, h, session = c2, h2, h2.Name()
				sel = 0
				setStatus("office " + session)
			}
		case "s":
			sub(func(*bufio.Reader) { _ = cmdMemory(nil) })
		case "c":
			sub(func(in *bufio.Reader) { _ = connectorsPopup(h, in) })
		}
	}
}

// col is a fixed-width column: cut to w-1 cells and one space of gutter.
func col(s string, w int) string { return pad(s, w-1) + " " }
