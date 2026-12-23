package main

// Direct shortcuts (no prefix), Omarchy style: Alt+key runs an office
// action at once, Alt+1..9 goes to agent N (herdr's own indexed keys skip
// an agent that is not running, and then do nothing at all). One table drives everything: `sb keys` (the list), the cheatsheet
// popup (Office: keys), the launcher (Office: launcher), the block
// `sb keys install` writes into herdr's config.toml, and the table in docs/herdr-ui.md
// (a test keeps it in step).

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

// keyBind is one shortcut: a plugin action. A "1..9" key stands for nine
// of them (Action + the digit).
type keyBind struct {
	Key, Action, Desc string
}

// keyTable: Alt, not Super (the OS and Windows Terminal keep Super), and
// none of herdr's defaults (all behind the prefix). Alt+Space (Windows
// Terminal's window menu), Alt+Enter (its full screen) and Claude Code's
// Alt+P / Alt+T are left alone.
var keyTable = []keyBind{
	{"alt+d", "dashboard", "office dashboard (live tab)"},
	{"alt+x", "launcher", "launcher: every office action, type to filter"},
	{"alt+>", "quick", "quick actions on a US keyboard (Alt+Shift+.)"},
	{"alt+:", "quick", "quick menu: everything, the focused agent's first; configurable (quick.json; Alt+Shift+. on a Spanish keyboard)"},
	{"alt+k", "keys", "shortcuts cheatsheet"},
	{"alt+1..9", "agent-", "go to agent 1..9 (the number in the sidebar; a stopped one starts, resumed)"},
	{"alt+j", "jump", "go to any agent: type part of its name"},
	{"alt+n", "next", "go to the next agent that needs you (approval, question, crash, mail for you, idle with mail)"},
	{"alt+y", "approvals", "approvals: everything that waits for you, in every open office (allow, always, deny)"},
	{"alt+m", "message-agent", "message the focused agent"},
	{"alt+g", "message-god", "message the orchestrator (god)"},
	{"alt+s", "steer", "steer the focused agent mid-turn"},
	{"alt+h", "halt", "halt / unhalt the focused agent"},
	{"alt+i", "inbox", "inbox (focused agent, or yours)"},
	{"alt+a", "hire", "hire an agent"},
	{"alt+e", "edit", "edit the focused agent (or pick one)"},
	{"alt+u", "open", "open / switch office"},
	{"alt+q", "manage", "manage popup (same views as the dashboard)"},
}

const (
	keysBegin = "# >>> scranton-branch keys >>>"
	keysEnd   = "# <<< scranton-branch keys <<<"
)

func registerKeysCmds() {
	register("keys", "direct Alt shortcuts: sb keys [install|uninstall|--markdown] [--config PATH]", cmdKeys)
}

// keysBlock is the config.toml block. indexed: also bind Alt+1..9 (left
// out when the config already has its own [keys.indexed]).
func keysBlock(indexed bool) string {
	var b strings.Builder
	b.WriteString(keysBegin + "\n")
	b.WriteString("# Written by `sb keys install`; `sb keys uninstall` removes it. Edits here are lost.\n")
	for _, k := range keyTable {
		if strings.HasSuffix(k.Key, "1..9") {
			if !indexed {
				continue
			}
			for n := 1; n <= 9; n++ {
				fmt.Fprintf(&b, "[[keys.command]]\nkey = \"alt+%d\"\ntype = \"plugin_action\"\ncommand = \"scranton-branch.agent-%d\"\ndescription = \"office: go to agent %d\"\n\n", n, n, n)
			}
			continue
		}
		fmt.Fprintf(&b, "[[keys.command]]\nkey = %q\ntype = \"plugin_action\"\ncommand = \"scranton-branch.%s\"\ndescription = %q\n\n", k.Key, k.Action, "office: "+k.Desc)
	}
	b.WriteString(keysEnd + "\n")
	return b.String()
}

// keysMarkdown is the shortcut table in docs/herdr-ui.md.
func keysMarkdown() string {
	var b strings.Builder
	b.WriteString("| Key | Does |\n|---|---|\n")
	for _, k := range keyTable {
		fmt.Fprintf(&b, "| %s | %s |\n", strings.ReplaceAll(k.Key, "alt+", "Alt+"), k.Desc)
	}
	return b.String()
}

// keysText is the plain list (sb keys, the cheatsheet).
func keysText() string {
	var b strings.Builder
	for _, k := range keyTable {
		fmt.Fprintf(&b, "  %-10s %s\n", strings.ReplaceAll(k.Key, "alt+", "Alt+"), k.Desc)
	}
	return b.String()
}

// titleLine names the terminal window after the office: herdr fills
// {workspace} with the workspace's label, which is the office's name, so a
// Stream Deck profile or a window manager can tell herdr and the office
// from the title. Marked, so uninstall finds it in the user's [ui] too; a
// window_title of the user's own is left alone.
const titleLine = `window_title = "🐐 {workspace}" # scranton-branch`

// barLine shows what waits for the human at the right of herdr's tab bar,
// from any workspace (sb waiting --line). Marked like titleLine; a
// tab_bar_right of the user's own is left alone (keysHint says what to add).
func barLine() string { return "tab_bar_right = [" + barEntry() + "] # scranton-branch" }

func barEntry() string {
	return fmt.Sprintf("{ type = \"command\", command = %q, interval_seconds = 5, timeout_seconds = 4 }", shQuote(sbBin())+" waiting --line")
}

// spacesTable adds a red line with it to every workspace in the sidebar
// (herdr hides the row while nothing waits), unless the user has a layout
// of their own.
const spacesTable = `[ui.sidebar.spaces]
rows = [["state_icon", "workspace"], ["branch", "git_status"], [{ token = "$sb_waiting", fg = "#ff5f5f", bold = true }]]
`

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var (
	barRe      = regexp.MustCompile(`(?m)^[ \t]*(ui\.)?tab_bar_right[ \t]*=`)
	ourBarRe   = regexp.MustCompile(`(?m)^tab_bar_right = .*# scranton-branch\n?`)
	spacesRe   = regexp.MustCompile(`(?m)^[ \t]*(\[ui\.sidebar\.spaces|\[ui\.sidebar\][ \t]*$|(ui\.)?sidebar\.spaces)`)
	uiRe       = regexp.MustCompile(`(?m)^[ \t]*\[ui\][ \t]*$`)
	titleRe    = regexp.MustCompile(`(?m)^[ \t]*window_title[ \t]*=`)
	ourTitleRe = regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(titleLine) + `\n?`)
)

// stripKeysBlock removes our block (and the blank line before it) and our
// window title.
func stripKeysBlock(s string) string {
	s = ourBarRe.ReplaceAllString(ourTitleRe.ReplaceAllString(s, ""), "")
	re := regexp.MustCompile(`(?s)\n*` + regexp.QuoteMeta(keysBegin) + `.*?` + regexp.QuoteMeta(keysEnd) + `\n?`)
	out := re.ReplaceAllString(s, "\n")
	if strings.TrimSpace(out) == "" {
		return ""
	}
	return strings.TrimRight(out, "\n") + "\n"
}

var indexedRe = regexp.MustCompile(`(?m)^\s*\[keys\.indexed\]`)

// withKeys is the config with our block in place (replacing an old one)
// and, unless the user set one, our window title: in their [ui] table when
// there is one (TOML allows a table once), else in the block.
func withKeys(s string) string {
	base := stripKeysBlock(s)
	block := keysBlock(!indexedRe.MatchString(base))
	ours := ""
	if !titleRe.MatchString(base) {
		ours += "\n" + titleLine
	}
	if !barRe.MatchString(base) {
		ours += "\n" + barLine()
	}
	if ours != "" {
		if loc := uiRe.FindStringIndex(base); loc != nil {
			base = base[:loc[1]] + ours + base[loc[1]:]
		} else {
			block = strings.Replace(block, keysEnd, "[ui]"+ours+"\n"+keysEnd, 1)
		}
	}
	if !spacesRe.MatchString(base) {
		block = strings.Replace(block, keysEnd, spacesTable+keysEnd, 1)
	}
	if base == "" {
		return block
	}
	return base + "\n" + block
}

// keysHint is what the user's own layout keeps install from adding.
func keysHint(cfg string) string {
	base, out := stripKeysBlock(cfg), ""
	if barRe.MatchString(base) {
		out += "your tab_bar_right stays as it is. To see what waits for you there, add this entry to it:\n  " + barEntry() + "\n"
	}
	if spacesRe.MatchString(base) {
		out += "your sidebar layout stays as it is. To see it there, add this row to [ui.sidebar.spaces]:\n  [{ token = \"$sb_waiting\", fg = \"#ff5f5f\", bold = true }]\n"
	}
	return out
}

// The Alt shortcuts in a herdr config (keysState).
const (
	keysNone      = "not installed"
	keysOld       = "from an older sb"
	keysInstalled = "installed"
)

// keysState says whether cfg has our block as this sb writes it. withKeys
// adds tables inside the block that depend on the rest of the config, so it
// is compared with what an install would write, never with keysBlock alone.
func keysState(cfg string) string {
	switch {
	case !strings.Contains(cfg, keysBegin):
		return keysNone
	case withKeys(cfg) != cfg:
		return keysOld
	}
	return keysInstalled
}

func herdrConfigPath(args []string) string {
	for i, a := range args {
		if a == "--config" && i+1 < len(args) {
			return args[i+1]
		}
	}
	if p := os.Getenv("HERDR_CONFIG_PATH"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "herdr", "config.toml")
}

// configCheck runs `herdr config check` on path: nil when it is clean.
var configCheck = func(path string) error {
	cmd := exec.Command("herdr", "config", "check")
	cmd.Env = append(os.Environ(), "HERDR_CONFIG_PATH="+path)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "config: ok") {
		return fmt.Errorf("herdr config check: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// configReload asks the running herdr server to reload config.toml.
var configReload = func() error {
	out, err := exec.Command("herdr", "server", "reload-config").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// editConfig backs path up, writes edit(old), checks it, and restores the
// backup when the check fails. It returns the backup's path ("" for a new
// file) and whether anything changed.
func editConfig(path string, edit func(string) string) (backup string, changed bool, err error) {
	old, rerr := os.ReadFile(path)
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return "", false, rerr
	}
	next := edit(string(old))
	if next == string(old) {
		return "", false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", false, err
	}
	mode := os.FileMode(0o644)
	if rerr == nil {
		backup = path + ".bak-" + time.Now().Format("20060102-150405")
		if err := os.WriteFile(backup, old, 0o600); err != nil {
			return "", false, err
		}
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	}
	if err := os.WriteFile(path, []byte(next), mode); err != nil {
		return backup, false, err
	}
	if cerr := configCheck(path); cerr != nil {
		if rerr == nil {
			_ = os.WriteFile(path, old, mode)
		} else {
			_ = os.Remove(path)
		}
		return backup, false, fmt.Errorf("%w (config restored)", cerr)
	}
	return backup, true, nil
}

func cmdKeys(args []string) error {
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
	}
	for _, a := range args {
		if a == "--markdown" {
			fmt.Print(keysMarkdown())
			return nil
		}
	}
	path := herdrConfigPath(args)
	switch sub {
	case "":
		fmt.Println("Scranton Branch direct shortcuts (no prefix):")
		fmt.Print(keysText())
		fmt.Println("\nInside Office: manage / dashboard: 1-4 or Tab switch views, ↑↓ select, Enter acts, q closes.")
		fmt.Printf("\nsb keys install   writes them into %s (backup first, checked with herdr config check)\nsb keys uninstall removes them\n", path)
		return nil
	case "install", "uninstall":
		edit, verb := withKeys, "installed in "
		if sub == "uninstall" {
			edit, verb = stripKeysBlock, "removed from "
		}
		backup, changed, err := editConfig(path, edit)
		if err != nil {
			return err
		}
		if b, err := os.ReadFile(path); err == nil && sub == "install" {
			defer fmt.Print(keysHint(string(b)))
		}
		if !changed {
			fmt.Println("nothing to change in " + path)
			return nil
		}
		fmt.Println(verb + path)
		if backup != "" {
			fmt.Println("backup: " + backup)
		}
		// The running server reads config.toml only at start or on reload
		// (field report: a new prefix+u did nothing until a reload).
		if err := configReload(); err != nil {
			fmt.Println("herdr server reload-config failed (" + err.Error() + "): run it yourself, or prefix+shift+r")
		} else {
			fmt.Println("herdr server reload-config: applied")
		}
		fmt.Println("A client attached with its own keybindings (herdr --remote-keybindings) needs a detach and reattach.")
		return nil
	}
	return fmt.Errorf("usage: sb keys [install|uninstall|--markdown] [--config PATH]")
}

// keysPopup is the cheatsheet (Office: keys): the table, then any key
// closes it.
func keysPopup() error {
	fmt.Print("\x1b[1mScranton Branch shortcuts\x1b[0m (no prefix)\n\n")
	fmt.Print(keysText())
	fmt.Print("\n\x1b[1mIn Office: manage / dashboard\x1b[0m\n")
	fmt.Print("  1-4, Tab   Agents · Activity · Conversations · Tasks & Deliverables\n")
	fmt.Print("  ↑↓ j k     select;  Enter focus / read / open;  q, Esc close\n")
	fmt.Print("  Agents     m message · t steer · h halt · i inbox · r restart · f fire · a hire\n")
	fmt.Print("  Threads    r reply as you;  Files: o system app, d folder\n")
	fmt.Print("\nNot bound yet? sb keys install (in a shell). Any key closes.")
	if term.IsTerminal(0) {
		if old, err := term.MakeRaw(0); err == nil {
			defer term.Restore(0, old)
		}
	}
	var b [16]byte
	_, _ = os.Stdin.Read(b[:])
	return nil
}

// actionTitle reads each action's title from the plugin's manifest
// (HERDR_PLUGIN_ROOT), falling back to the id.
func actionTitles() map[string]string {
	out := map[string]string{}
	root := os.Getenv("HERDR_PLUGIN_ROOT")
	if root == "" {
		if exe, err := os.Executable(); err == nil {
			root = filepath.Dir(filepath.Dir(exe))
		}
	}
	f, err := os.Open(filepath.Join(root, "herdr-plugin.toml"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inAction, id := false, ""
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(l, "[["):
			inAction, id = l == "[[actions]]", ""
		case inAction && strings.HasPrefix(l, "id ="):
			id = strings.Trim(strings.TrimSpace(strings.TrimPrefix(l, "id =")), `"`)
		case inAction && strings.HasPrefix(l, "title =") && id != "":
			out[id] = strings.Trim(strings.TrimSpace(strings.TrimPrefix(l, "title =")), `"`)
		}
	}
	return out
}

// launcherItems are the actions, filtered by every word of q (any order,
// case-insensitive, on the title, id and key).
func launcherItems(q string, titles map[string]string) []string {
	keyOf := map[string]string{}
	for _, k := range keyTable {
		if k.Action != "" {
			keyOf[k.Action] = strings.ReplaceAll(k.Key, "alt+", "Alt+")
		}
	}
	var out []string
	for _, id := range actionIDs {
		if id == "launcher" || id == "open-link" || strings.HasPrefix(id, "agent-") {
			continue
		}
		hay := strings.ToLower(id + " " + titles[id] + " " + keyOf[id])
		ok := true
		for _, w := range strings.Fields(strings.ToLower(q)) {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, id)
		}
	}
	return out
}

// launcherPopup (Office: launcher): type to filter the office actions,
// ↑↓ select, Enter runs one (with the context the launcher was opened
// in), Esc closes.
func launcherPopup() error {
	if !term.IsTerminal(0) {
		for _, id := range launcherItems("", actionTitles()) {
			fmt.Println(id)
		}
		return nil
	}
	titles := actionTitles()
	keyOf := map[string]string{}
	for _, k := range keyTable {
		if k.Action != "" {
			keyOf[k.Action] = strings.ReplaceAll(k.Key, "alt+", "Alt+")
		}
	}
	old, err := term.MakeRaw(0)
	if err != nil {
		return err
	}
	defer term.Restore(0, old)
	fmt.Print("\x1b[?25l")
	defer fmt.Print("\x1b[?25h")
	q, sel := "", 0
	for {
		items := launcherItems(q, titles)
		sel = clampInt(sel, 0, max(len(items)-1, 0))
		w, h, err := term.GetSize(0)
		if err != nil {
			w, h = 80, 20
		}
		w = max(w, 30) - 1
		var b strings.Builder
		b.WriteString("\x1b[H\x1b[2J\x1b[1m> \x1b[0m" + cutWidth(q, w-2) + "\x1b[7m \x1b[0m\r\n")
		avail := max(h-3, 1)
		top := manageTop(sel, len(items), avail)
		for i := top; i < min(top+avail, len(items)); i++ {
			id := items[i]
			line := pad(keyOf[id], 7) + orDefaultStr(titles[id], id)
			if i == sel {
				b.WriteString("\x1b[7m▶ " + pad(line, w-2) + "\x1b[0m\r\n")
			} else {
				b.WriteString("  " + cutWidth(line, w-2) + "\r\n")
			}
		}
		if len(items) == 0 {
			b.WriteString("  (no action matches)\r\n")
		}
		fmt.Print(b.String())
		k := nextKey(time.Hour)
		if t, ok := pasteText(k); ok {
			q += strings.TrimSpace(t)
			continue
		}
		switch {
		case k == "\x1b" || k == "\x03":
			return nil
		case isUp(k) && k != "k":
			sel--
		case isDown(k) && k != "j":
			sel++
		case k == "\r" || k == "\n":
			if len(items) == 0 {
				continue
			}
			term.Restore(0, old)
			return runActionFromLauncher(items[sel])
		case k == "\x7f" || k == "\x08":
			if r := []rune(q); len(r) > 0 {
				q = string(r[:len(r)-1])
			}
		case k == "\x15":
			q = ""
		case !strings.HasPrefix(k, "\x1b") && len(k) > 0 && k[0] >= 0x20:
			q += k
			sel = 0
		}
	}
}

// runActionFromLauncher runs `sb action <id>` with the context the
// launcher itself was opened in (its focused pane, its workspace).
func runActionFromLauncher(id string) error {
	cmd := exec.Command(sbBin(), "action", id)
	// herdr shows one popup at a time: the action outlives this one (its own
	// session) and opens its popup once this one is gone (openPopup).
	env := append(os.Environ(), "SB_AFTER_POPUP=1")
	if ctx := os.Getenv("SB_CTX"); ctx != "" {
		env = append(env, "HERDR_PLUGIN_CONTEXT_JSON="+ctx)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
