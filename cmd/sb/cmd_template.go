package main

// sb office template: an office's setup, to start others like it
// (transfer/template.go).

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/transfer"
)

const templateUsage = `usage:
  sb office template [list]
  sb office template save NAME [--note TEXT] [--git-from AGENT] [--force]   from this workspace's office
  sb office template show NAME
  sb office template apply NAME [OFFICE]      to this office, or another one
  sb office template rm NAME
  sb office new NAME --project DIR --template T
It keeps the settings (god powers, house rules, models, caps), the policy, the
connectors without their secrets, and the git rules new agents start with
(--git-from: those of AGENT). Agents, mail, memory and folders stay out.`

func cmdOfficeTemplate(w io.Writer, session string, args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if os.Getenv("SB_AGENT") != "" {
		return errors.New("templates are yours: an agent does not read or change them")
	}
	switch sub {
	case "list", "ls":
		ts := transfer.Templates()
		if len(ts) == 0 {
			fmt.Fprintln(w, "No templates. Save one from an office: sb office template save NAME")
		}
		for _, t := range ts {
			fmt.Fprintln(w, strings.Join(t.Lines(), "\n"))
		}
		return nil
	case "save":
		fs := flag.NewFlagSet("office template save", flag.ContinueOnError)
		note := fs.String("note", "", "what it is for")
		gitFrom := fs.String("git-from", "", "the agent whose git rules new agents get")
		force := fs.Bool("force", false, "replace one of that name")
		words, err := parseMixed(fs, args)
		if err != nil {
			return err
		}
		if len(words) != 1 {
			return errors.New(templateUsage)
		}
		_, h, err := openHive()
		if err != nil {
			return err
		}
		t, err := transfer.SaveTemplate(h, words[0], *note, *gitFrom, *force)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, strings.Join(t.Lines(), "\n"))
		fmt.Fprintf(w, "saved. A new office with it: sb office new NAME --project DIR --template %s\n", t.Name)
		return nil
	case "show":
		if len(args) != 1 {
			return errors.New(templateUsage)
		}
		t, err := transfer.LoadTemplate(args[0])
		if err != nil {
			return err
		}
		fmt.Fprintln(w, strings.Join(t.Lines(), "\n"))
		return nil
	case "rm", "remove":
		if len(args) != 1 {
			return errors.New(templateUsage)
		}
		if err := transfer.RemoveTemplate(args[0]); err != nil {
			return err
		}
		fmt.Fprintln(w, "removed", args[0])
		return nil
	case "apply":
		if len(args) < 1 || len(args) > 2 {
			return errors.New(templateUsage)
		}
		t, err := transfer.LoadTemplate(args[0])
		if err != nil {
			return err
		}
		var h *hive.Hive
		if len(args) == 2 {
			if !hive.OfficeExists(session, args[1]) {
				return fmt.Errorf("no office %q", hive.Clean(args[1], 32))
			}
			h = &hive.Hive{Root: hive.OfficeRoot(session, args[1])}
		} else if _, h, err = openHive(); err != nil {
			return err
		}
		notes, err := applyTemplate(h, t)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "office %s is set up as %s; its agents take it on their next start\n", h.Name(), t.Name)
		for _, n := range notes {
			fmt.Fprintln(w, "  to do:", n)
		}
		return nil
	}
	return errors.New(templateUsage)
}

func applyTemplate(h *hive.Hive, t *transfer.Template) ([]string, error) {
	notes, err := transfer.ApplyTemplate(h, t, policyWho())
	if err != nil {
		return notes, err
	}
	return notes, writeMCPConfigs(h)
}

// newFromTemplate makes the office, set up but not open. A failure leaves no
// half-made office behind unseen: it says what is there.
func newFromTemplate(session, name, project, tmpl string) ([]string, error) {
	t, err := transfer.LoadTemplate(tmpl)
	if err != nil {
		return nil, err
	}
	if err := hive.CheckNewOfficeName(session, name); err != nil {
		return nil, err
	}
	if project != "" {
		if project = expandPath(project, ""); !isDir(project) {
			return nil, fmt.Errorf("project %s is not a folder", project)
		}
	}
	h, err := hive.CreateOffice(session, name, project)
	if err != nil {
		return nil, err
	}
	notes, err := applyTemplate(h, t)
	if err != nil {
		return nil, fmt.Errorf("office %s exists now, but the template did not go in whole: %w (sb office template apply %s %s)", name, err, tmpl, name)
	}
	return notes, nil
}
