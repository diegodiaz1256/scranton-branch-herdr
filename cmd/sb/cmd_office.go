package main

// Offices, like the original app's: each office is its own hive with its
// own god and workers, bound to a herdr workspace. Nothing starts when
// herdr opens; the human opens an office (Office: open), which starts or
// resumes its orchestrator. Several offices may run side by side, each in
// its own workspace(s); opening another one asks whether the running ones
// keep running.

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerOfficeCmds() {
	register("office", "offices: list [--json] | open <name> | new <name> --project DIR | tabs [own|ask|close|keep] | close [name] [--graceful|--now|--cancel] [--timeout 5m] | graceful [on|off] [--timeout SECS] | rename <old> <new> [--close] | settings [--power NAME=on|off] [--rules TEXT|--rules-file FILE] [--god|--hire|--temp ENGINE=MODEL/EFFORT,...] … | gather | template [list|save|show|apply|rm] | project [list|add DIR|remove DIR] | current | export <name> [-o FILE] | import <file|app-office> [--name N] [--project DIR]", cmdOffice)
}

func cmdOffice(args []string) error {
	args, asJSON := hasJSON(args)
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if sub == "export" || sub == "import" {
		return cmdOfficeTransfer(sub, args) // cmd_transfer.go
	}
	c := herdr.New()
	office.HireBin = sbBin()
	s := office.Session(c)
	switch sub {
	case "list":
		if asJSON {
			return printJSON(officesJSON(c))
		}
		fmt.Print(officeListText(c))
		return nil
	case "project", "projects":
		_, h, err := openHive()
		if err != nil {
			return err
		}
		return cmdOfficeProjects(os.Stdout, h, args)
	case "current":
		root, err := officeRoot(c)
		if err != nil {
			return err
		}
		fmt.Println((&hive.Hive{Root: root}).Name())
		return nil
	case "new", "open":
		fs := flag.NewFlagSet("office "+sub, flag.ContinueOnError)
		project := fs.String("project", "", "the office's project folder (workers' default folder)")
		ws := fs.String("workspace", os.Getenv("HERDR_WORKSPACE_ID"), "herdr workspace to bind it to")
		noGod := fs.Bool("no-orchestrator", false, "open it without starting its orchestrator")
		closeOthers := fs.Bool("close-others", false, "close the offices that run now (by default they keep running)")
		tmpl := fs.String("template", "", "new: set it up as this template (sb office template list)")
		tabs := fs.String("tabs", "", "own (a workspace of its own, the default) | ask | close | keep: where it opens and what happens to the tabs open there")
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return fmt.Errorf("usage: sb office %s <name> [--project DIR] [--template T]", sub)
		}
		name := args[0]
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if sub == "new" && hive.OfficeExists(s, name) {
			return fmt.Errorf("office %q exists: sb office open %s", name, name)
		}
		if sub == "open" && !hive.OfficeExists(s, name) && *project == "" {
			return fmt.Errorf("no office %q: sb office new %s --project DIR", name, name)
		}
		if *tmpl != "" {
			if hive.OfficeExists(s, name) {
				return fmt.Errorf("office %s exists: sb office template apply %s %s", name, *tmpl, name)
			}
			notes, err := newFromTemplate(s, name, *project, *tmpl)
			if err != nil {
				return err
			}
			for _, n := range notes {
				fmt.Println("  to do:", n)
			}
		}
		if *closeOthers {
			for _, live := range office.RunningOffices(c) {
				if live == name {
					continue
				}
				if _, err := office.CloseOffice(c, &hive.Hive{Root: hive.OfficeRoot(s, live)}); err != nil {
					return fmt.Errorf("close %s: %w", live, err)
				}
				fmt.Printf("office %s closed\n", live)
			}
		}
		h, msg, err := openOffice(c, name, *project, *ws, !*noGod, *tabs)
		if err != nil {
			return err
		}
		fmt.Printf("office %s open (%s): %s\n", name, h.Root, msg)
		return nil
	case "tabs":
		return cmdOfficeTabs(args)
	case "template", "templates":
		return cmdOfficeTemplate(os.Stdout, s, args)
	case "gather":
		_, h, err := openHive()
		if err != nil {
			return err
		}
		msg, err := gatherOffice(c, h)
		if err != nil {
			return err
		}
		fmt.Println(msg)
		return nil
	case "settings":
		return cmdOfficeSettings(args) // cmd_rolemodels.go
	case "rename":
		return cmdOfficeRename(c, args)
	case "graceful":
		_, h, err := openHive()
		if err != nil {
			return err
		}
		return cmdOfficeGraceful(h, args)
	case "close":
		cancel := slices.Contains(args, "--cancel")
		args = slices.DeleteFunc(args, func(a string) bool { return a == "--cancel" })
		mode, args, err := parseClose("office close", args)
		if err != nil {
			return err
		}
		var root string
		if len(args) > 0 {
			if !hive.OfficeExists(s, args[0]) {
				return fmt.Errorf("no office %q", args[0])
			}
			root = hive.OfficeRoot(s, args[0])
		} else {
			r, err := officeRoot(c)
			if err != nil {
				return err
			}
			root = r
		}
		h := &hive.Hive{Root: root}
		if cancel {
			return cancelClosing(c, h)
		}
		if mode.gracefulFor(h) {
			return gracefulClose(c, h, mode.timeout, false)
		}
		stopped, err := office.CloseOffice(c, h)
		if err != nil {
			return err
		}
		fmt.Printf("office %s closed; stopped %d agent(s) %s\n", h.Name(), len(stopped), strings.Join(stopped, ", "))
		return nil
	}
	return fmt.Errorf("unknown: sb office %s", sub)
}

// openOffice creates the office if needed, binds the workspace, marks it
// open in this herdr server and (god) starts or resumes its orchestrator.
func openOffice(c *herdr.Client, name, project, ws string, god bool, tabs string) (*hive.Hive, string, error) {
	s := office.Session(c)
	if !hive.NameRe.MatchString(name) {
		return nil, "", errors.New("office name must match [a-z][a-z0-9_-]{0,31}")
	}
	if project != "" {
		abs := expandPath(project, "") // ~ too, when it reached us unexpanded
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return nil, "", fmt.Errorf("project %s is not a folder", abs)
		}
		project = abs
	}
	var h *hive.Hive
	var err error
	if hive.OfficeExists(s, name) {
		if h, err = hive.Open(hive.OfficeRoot(s, name)); err != nil {
			return nil, "", err
		}
		if project != "" {
			_ = h.UpdateOffice(func(o *hive.Office) { o.Project = project })
		}
	} else if h, err = hive.CreateOffice(s, name, project); err != nil {
		return nil, "", err
	}
	// A clean workspace of its own by default; with --tabs ask|close|keep the
	// caller's, and then what happens to the tabs open there is the human's
	// choice (never closed unless it says close).
	mode, err := resolveTabsMode(tabs)
	if err != nil {
		return nil, "", err
	}
	caller := os.Getenv("HERDR_PANE_ID")
	if ws, err = office.OpenWorkspace(c, h, ws, mode, caller); err != nil {
		return nil, "", err
	}
	office.BindOffice(c, h, ws)
	office.Activate(c, h)
	var stray []office.StrayTab
	target := ""
	if mode != office.TabsOwn {
		if target = office.TargetWorkspace(c, h, ws); target != "" {
			stray, _ = office.StrayTabs(c, target, caller, h)
		}
	}
	msg, err := "orchestrator not started", error(nil)
	if god {
		msg, err = startOrchestrator(c, h, ws)
	}
	// Closed after the start, so the workspace never runs out of tabs.
	switch {
	case len(stray) == 0:
	case mode == office.TabsClose:
		msg += fmt.Sprintf("; closed %d other tab(s)", office.CloseStray(c, target, stray))
	case mode == office.TabsAsk:
		msg += fmt.Sprintf("; %d other tab(s) in this workspace kept: --tabs close closes them, --tabs own opens offices in a workspace of their own", len(stray))
	}
	office.ReportOfficeMeta(c, h) // clients see it open
	return h, msg, err
}

// resolveTabsMode: the --tabs flag, else the saved choice.
func resolveTabsMode(flag string) (string, error) {
	m, err := office.ParseTabsMode(flag)
	if err != nil {
		return "", err
	}
	if m == "" {
		m = office.OpenTabsPref()
	}
	return m, nil
}

// startOrchestrator starts or resumes the office's god; a short note.
func startOrchestrator(c *herdr.Client, h *hive.Hive, ws string) (string, error) {
	god := h.Office().Orchestrator
	if a, err := office.LiveAgent(c, h, god); err != nil {
		return "", err
	} else if a != nil {
		_ = c.Call("agent.focus", map[string]any{"target": a.PaneID}, nil)
		return god + " is " + displayState(a.Status), nil
	}
	if _, err := h.Role(god); err == nil {
		res, err := office.Restart(c, h, god, 60*time.Second)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s resumed (%s)", res.Name, displayState(res.Status)), nil
	}
	res, err := office.Hire(c, h, office.HireOpts{Name: god, Role: "orchestrator", Orchestrator: true, Workspace: ws, Timeout: 60 * time.Second, SbBin: sbBin()})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s started (%s, sandbox %s)", res.Name, displayState(res.Status), res.Sandbox), nil
}

func officeListText(c *herdr.Client) string {
	s := office.Session(c)
	running := office.RunningOffices(c)
	list := hive.ListOffices(s)
	if len(list) == 0 {
		return "  (no offices yet)\n"
	}
	var b strings.Builder
	for i, o := range list {
		mark := " "
		if slices.Contains(running, o.Name) {
			mark = "●"
		}
		used := "never"
		if !o.LastUsed.IsZero() {
			used = o.LastUsed.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(&b, " %s %d) %-16s %2d agent(s)  last used %s  %s\n", mark, i+1, hive.Clean(o.Name, 32), o.Agents, used, hive.Clean(o.Project, 80))
	}
	return b.String()
}

// officePicker is the Office: open popup: pick an office (number or name)
// or make a new one (n). It runs `then` (a plugin action) in the office
// afterwards. true if an office was opened.
func officePicker(c *herdr.Client, in *bufio.Reader, ws, cwd, then string) bool {
	s := office.Session(c)
	fmt.Print("\x1b[1mScranton Branch · offices\x1b[0m  (● running)\n\n")
	fmt.Print(officeListText(c))
	fmt.Print("\nNumber or name opens it · n new office · Enter or Esc cancels\n> ")
	line, ok := readLine(in)
	if !ok {
		return false
	}
	list := hive.ListOffices(s)
	name, project := "", ""
	if strings.EqualFold(line, "n") {
		for {
			fmt.Print("office name ([a-z][a-z0-9_-]{0,31}): ")
			if name, ok = readLine(in); !ok {
				return false
			}
			if hive.NameRe.MatchString(name) {
				break
			}
			fmt.Printf("  %q: use a lowercase letter, then up to 31 of a-z 0-9 _ -\n", name)
		}
		base := cwd // relative folders are relative to the pane's folder
		if home, _ := os.UserHomeDir(); cwd == home {
			cwd = ""
		}
		for {
			fmt.Printf("project folder (~ and relative paths are fine) [%s]: ", cwd)
			l, ok := readInput(in)
			if !ok {
				return false
			}
			if l == "" {
				l = cwd
			}
			if l == "" {
				fmt.Println("  a project folder is required")
				continue
			}
			project = expandPath(l, base)
			if st, err := os.Stat(project); err != nil || !st.IsDir() {
				fmt.Printf("  %s is not a folder\n", project)
				continue
			}
			break
		}
		if hive.OfficeExists(s, name) {
			fmt.Printf("office %s exists: opening it\n", name)
		}
	} else if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(list) {
		name = list[n-1].Name
	} else {
		name = line
		if !hive.OfficeExists(s, name) {
			fmt.Printf("no office %q (n makes a new one)\n", name)
			pause(in)
			return false
		}
	}
	var others []string
	for _, n := range office.RunningOffices(c) {
		if n != name {
			others = append(others, n)
		}
	}
	if len(others) > 0 {
		live := strings.Join(others, ", ")
		fmt.Printf("%s is running. Enter keeps it running and opens %s · c closes it first (its agents stop; folders, mail and memory stay) · Esc cancels: ", live, name)
		l, ok := readInput(in)
		if !ok {
			return false
		}
		switch strings.ToLower(l) {
		case "", "k", "y":
		case "c":
			for _, n := range others {
				if _, err := office.CloseOffice(c, &hive.Hive{Root: hive.OfficeRoot(s, n)}); err != nil {
					fmt.Println("close:", err)
					pause(in)
					return false
				}
			}
		default:
			return false
		}
	}
	fmt.Printf("opening %s…\n", name)
	h, msg, err := openOffice(c, name, project, ws, true, "")
	if err != nil {
		fmt.Println(err)
		pause(in)
		return false
	}
	toast(c, "Office "+name+" open", msg)
	if then == "manage" {
		os.Setenv("SB_OFFICE", h.Name()) // the view runs next, in this popup
	}
	if then != "" && then != "open" && then != "manage" {
		os.Setenv("SB_OFFICE", h.Name())
		if err := runAction(c, h, then, pluginCtx{FocusedPaneCwd: cwd, WorkspaceID: ws}); err != nil {
			toast(c, "Scranton Branch: "+then, err.Error())
		}
	}
	return true
}

func pause(in *bufio.Reader) {
	fmt.Print("press Enter to close")
	_, _ = in.ReadString('\n')
}

// cmdOfficeRename: sb office rename OLD NEW [--close]. Only a closed
// office is renamed; --close closes it first.
func cmdOfficeRename(c *herdr.Client, args []string) error {
	fs := flag.NewFlagSet("office rename", flag.ContinueOnError)
	closeIt := fs.Bool("close", false, "close the office first when it is open (its agents stop)")
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if args = fs.Args(); len(args) > 0 {
			pos, args = append(pos, args[0]), args[1:]
		}
	}
	if len(pos) != 2 {
		return errors.New("usage: sb office rename <old> <new> [--close]")
	}
	text, err := renameOffice(c, pos[0], pos[1], *closeIt)
	if err != nil {
		return err
	}
	fmt.Println(text)
	return nil
}

// renameOffice renames an office (closing it first when closeIt); what it
// did, in a few lines.
func renameOffice(c *herdr.Client, from, to string, closeIt bool) (string, error) {
	s := office.Session(c)
	if closeIt && hive.OfficeExists(s, from) && slices.Contains(office.RunningOffices(c), from) {
		if _, err := office.CloseOffice(c, &hive.Hive{Root: hive.OfficeRoot(s, from)}); err != nil {
			return "", fmt.Errorf("office not renamed: close %s: %w", from, err)
		}
	}
	res, err := office.RenameOffice(c, from, to)
	if errors.Is(err, office.ErrOfficeRunning) && !closeIt {
		err = fmt.Errorf("%w (or sb office rename %s %s --close)", err, from, to)
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "office %s is now %s (%s)", from, to, res.Root)
	if n := len(res.Rewritten); n > 0 {
		fmt.Fprintf(&b, "; %d file(s) updated", n)
	}
	if n := len(res.Worktrees); n > 0 {
		fmt.Fprintf(&b, "; %d worktree(s) repaired", n)
	}
	if res.Transcripts > 0 {
		fmt.Fprintf(&b, "; %d Claude transcript file(s) copied", res.Transcripts)
	}
	if n := len(res.Workspaces); n > 0 {
		fmt.Fprintf(&b, "; %d workspace(s) relabeled", n)
	}
	for _, w := range res.Warnings {
		b.WriteString("\nwarning: " + w)
	}
	return b.String(), nil
}

// cmdOfficeTabs shows or sets where offices open: own (a clean workspace of
// their own, the default) or in the caller's (ask | close | keep: what to do
// with the tabs open there).
func cmdOfficeTabs(args []string) error {
	if len(args) == 0 {
		fmt.Println(office.OpenTabsPref())
		return nil
	}
	m, err := office.ParseTabsMode(args[0])
	if err != nil || m == "" {
		return fmt.Errorf("usage: sb office tabs [own|ask|close|keep]: own opens each office in a workspace of its own; ask, close and keep open it in your workspace and ask, close or keep the tabs open there")
	}
	if err := office.SetOpenTabsPref(m); err != nil {
		return err
	}
	fmt.Println("offices open with tabs=" + m)
	return nil
}

// cmdOfficeProjects is sb office project: the office's project folders.
// The first is the main one (new agents start there; Setup or sb office
// open --project changes it); the orchestrator hires in any of them.
func cmdOfficeProjects(out io.Writer, h *hive.Hive, args []string) error {
	usage := errors.New("usage: sb office project [list] | add DIR | remove DIR")
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch {
	case sub == "list" && len(args) == 0:
	case (sub == "add" || sub == "remove" || sub == "rm") && len(args) == 1:
		home, _ := os.UserHomeDir()
		dir := expandPath(args[0], home)
		if sub == "add" {
			if !isDir(dir) {
				return fmt.Errorf("%s is not a folder", dir)
			}
			if err := office.CheckCwd(h, dir, ""); err != nil {
				return err
			}
		}
		var err error
		if sub == "add" {
			err = office.AddProject(h, dir)
		} else {
			err = office.RemoveProject(h, dir)
		}
		if err != nil {
			return err
		}
	default:
		return usage
	}
	dirs := h.Office().ProjectDirs()
	if len(dirs) == 0 {
		fmt.Fprintln(out, "no project folder: the orchestrator may hire in any safe folder (sb office project add DIR)")
		return nil
	}
	for i, d := range dirs {
		mark := ""
		if i == 0 && h.Office().Project != "" {
			mark = "  (main: new agents start here)"
		}
		fmt.Fprintf(out, "  %s%s\n", tilde(d), mark)
	}
	fmt.Fprintln(out, "The orchestrator hires and starts temps inside these folders (and research/); git over SSH from God's Git power reads their remotes.")
	return nil
}
