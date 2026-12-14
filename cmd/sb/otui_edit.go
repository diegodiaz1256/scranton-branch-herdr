package main

// The TUI's edit dialogs: an agent (e in Agents) and the office's settings
// (","). `sb edit` is the first one's command.

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func registerEditCmds() {
	register("edit", "change an agent: sb edit <name> [--role R] [--goal G] [--model M] [--kind K] [--cwd DIR] [--auto=true|false]", cmdEdit)
}

func cmdEdit(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: sb edit <name> [--role R] [--goal G] [--model M] [--kind K] [--cwd DIR] [--auto=true|false]")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	name := args[0]
	if !hive.NameRe.MatchString(name) {
		return fmt.Errorf("bad agent name %q", hive.Clean(name, 40))
	}
	e, err := office.CurrentEdit(h, name)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	fs.StringVar(&e.Role, "role", e.Role, "what it does")
	fs.StringVar(&e.Goal, "goal", e.Goal, "standing goal")
	fs.StringVar(&e.Model, "model", e.Model, "claude model (empty: the default)")
	fs.StringVar(&e.Kind, "kind", e.Kind, "engine (a new session)")
	fs.StringVar(&e.Cwd, "cwd", e.Cwd, "folder (a new session)")
	fs.BoolVar(&e.Auto, "auto", e.Auto, "claude: do not ask for permissions (sandbox and guard stay on)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected %q", fs.Arg(0))
	}
	msg, err := office.Edit(c, h, name, e)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

func (m *tuiModel) openEdit(name string) {
	if m.h == nil {
		return
	}
	e, err := office.CurrentEdit(m.h, name)
	if err != nil {
		m.status = err.Error()
		return
	}
	god := m.h.Office().Orchestrator == name
	with := func(f field, hint string) field { f.hint = hint; return f }
	fs := []field{
		with(textField("Role", e.Role, "what it does, e.g. backend dev"), "shown under its name in the sidebar"),
		with(textField("Goal", e.Goal, "standing goal (optional)"), "what it works towards in every task"),
		with(textField("Model", e.Model, "default"), "claude only: opus, sonnet, haiku or a full name; empty: the default"),
		toggleField("No permission prompts", e.Auto, "claude only; the sandbox and the guard stay on"),
	}
	if !god {
		fs = append(fs, with(selectField("Engine", engineKinds, e.Kind), "another engine starts a new session"),
			with(textField("Folder", tilde(e.Cwd), ""), "another folder starts a new session"))
	}
	m.modal = newForm("Edit "+hive.Clean(name, 32), fs, func(m *tuiModel, v []string) tea.Cmd {
		n := e
		n.Role, n.Goal, n.Model, n.Auto = v[0], v[1], v[2], v[3] == "y"
		if !god {
			n.Kind = v[4]
			if v[5] != tilde(e.Cwd) {
				n.Cwd = expandPath(v[5], e.Cwd)
				if !isDir(n.Cwd) {
					m.modal.err = n.Cwd + " is not a folder"
					m.modal.focusField(5)
					return nil
				}
			}
		}
		m.status = "saving " + name + "…"
		return m.run(func() statusMsg {
			msg, err := office.Edit(m.c, m.h, name, n)
			if err != nil {
				return failed("edit: " + err.Error())
			}
			return statusMsg{text: msg, reload: true}
		})
	})
	m.modal.ok = "Save"
}

// openSettings edits the office itself: its project and its limits.
func (m *tuiModel) openSettings() {
	if m.h == nil {
		return
	}
	o := m.h.Office()
	with := func(f field, hint string) field { f.hint = hint; return f }
	num := func(v float64) string {
		if v == 0 {
			return ""
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	m.modal = newForm("Settings of office "+hive.Clean(m.h.Name(), 32), []field{
		with(textField("Project folder", tilde(o.Project), "none"), "where new agents work unless you say otherwise"),
		toggleField("Hire without asking", o.AutoApproveHires, "the orchestrator's hires start without your approval"),
		with(textField("Daily cap, agent", num(o.CostCapUSD), "no cap"), "USD one agent may spend a day; it stops there"),
		with(textField("Daily cap, office", num(o.OfficeCapUSD), "no cap"), "USD the whole office may spend a day"),
	}, func(m *tuiModel, v []string) tea.Cmd {
		project := o.Project
		if strings.TrimSpace(v[0]) == "" {
			project = ""
		} else if v[0] != tilde(o.Project) {
			base, _ := os.UserHomeDir()
			project = expandPath(v[0], base)
			if !isDir(project) {
				m.modal.err = project + " is not a folder"
				m.modal.focusField(0)
				return nil
			}
			if err := office.CheckCwd(m.h, project, ""); err != nil {
				m.modal.err = err.Error()
				m.modal.focusField(0)
				return nil
			}
		}
		var caps [2]float64
		for i := range caps {
			t := strings.TrimPrefix(strings.TrimSpace(v[2+i]), "$")
			if t == "" {
				continue
			}
			f, err := strconv.ParseFloat(strings.Replace(t, ",", ".", 1), 64)
			if err != nil || !(f >= 0 && f < 1e6) {
				m.modal.err = "a cap is an amount in USD, or empty for none"
				m.modal.focusField(2 + i)
				return nil
			}
			caps[i] = f
		}
		auto := v[1] == "y"
		return m.run(func() statusMsg {
			if err := m.h.UpdateOffice(func(o *hive.Office) {
				o.Project, o.AutoApproveHires, o.CostCapUSD, o.OfficeCapUSD = project, auto, caps[0], caps[1]
			}); err != nil {
				return failed("settings: " + err.Error())
			}
			return statusMsg{text: "office settings saved", reload: true}
		})
	})
	m.modal.ok = "Save"
}
