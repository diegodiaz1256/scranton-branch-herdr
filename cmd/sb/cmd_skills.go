package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/skills"
)

func registerSkillsCmds() {
	register("skills", "office skills: list | show <skill> | add <path|git url|https url|archive> [--path P] [--agents a,b|*] | remove <skill> | enable <skill> <agent...|*> | disable <skill> [agent...] | sync [agent...] | market ...", cmdSkills)
}

const skillsUsage = `sb skills: the office's agent skills (bundled ones reach every agent)
  list                                   every skill and who gets it
  show <skill>                           its SKILL.md
  add <src> [--path P] [--agents a,b|*]  install into the office (default: everyone)
        src: a folder, an archive (.zip .tar .tar.gz .tgz), a git URL,
             or https (a GitHub folder/repo, or an archive)
  remove <skill>                         uninstall an office skill
  enable <skill> <agent...|*>            give it to agents (or everyone)
  disable <skill> [agent...]             take it away (no agent: from everyone)
  sync [agent...]                        refresh agents' skill folders now
                                         (agents load them on their next start)
  market list                            skill sources
  market add <https://github.com/o/r[/tree/ref/path]> [label]
  market remove <id>
  market browse [id] [words] [--refresh] browse a source (network only if
                                         no cached listing, or --refresh)
  market install <name> [--from id] [--agents a,b|*]
Agents get skills at their next start: Claude Code as the "office" plugin,
Codex in its own CODEX_HOME/skills, other CLIs as an index in their prompt.
A skill file you edit in hive/.skills/<agent>/ is never overwritten.`

// flagVal pulls "--name value" (or --name=value) out of args.
func flagVal(args []string, name string) (string, []string) {
	var rest []string
	val := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == name && i+1 < len(args):
			val = args[i+1]
			i++
		case strings.HasPrefix(a, name+"="):
			val = strings.TrimPrefix(a, name+"=")
		default:
			rest = append(rest, a)
		}
	}
	return val, rest
}

func flagBool(args []string, name string) (bool, []string) {
	var rest []string
	on := false
	for _, a := range args {
		if a == name {
			on = true
		} else {
			rest = append(rest, a)
		}
	}
	return on, rest
}

func splitAgents(s string) []string {
	if s == "" {
		return nil
	}
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

func whoText(agents []string) string {
	switch {
	case len(agents) == 0:
		return "nobody"
	case len(agents) == 1 && agents[0] == "*":
		return "everyone"
	}
	return strings.Join(agents, ",")
}

func cmdSkills(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if sub == "help" || sub == "-h" || sub == "--help" {
		fmt.Println(skillsUsage)
		return nil
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	switch sub {
	case "list", "ls":
		list, err := skills.List(h)
		if err != nil {
			return err
		}
		for _, s := range list {
			fmt.Printf("%-24s %-8s %-16s %s\n", hive.Clean(s.Name, 24), s.Scope, hive.Clean(whoText(s.Agents), 16), hive.Clean(s.Description, 100))
		}
		return nil
	case "show":
		if len(args) != 1 {
			return errors.New("usage: sb skills show <skill>")
		}
		list, _ := skills.List(h)
		for _, s := range list {
			if strings.EqualFold(s.Name, args[0]) || strings.EqualFold(s.Dir, args[0]) {
				fmt.Print(skills.SkillMD(h, s))
				return nil
			}
		}
		return fmt.Errorf("no skill %s", args[0])
	case "add", "install":
		p, rest := flagVal(args, "--path")
		ag, rest := flagVal(rest, "--agents")
		if len(rest) != 1 {
			return errors.New("usage: sb skills add <folder|archive|git url|https url> [--path P] [--agents a,b|*]")
		}
		r, err := skills.Add(h, rest[0], skills.AddOpts{Path: p, Agents: splitAgents(ag)})
		if err != nil {
			return err
		}
		printAdded(r)
		return syncAll(h, nil)
	case "remove", "rm", "uninstall":
		if len(args) != 1 {
			return errors.New("usage: sb skills remove <skill>")
		}
		e, err := skills.Remove(h, args[0])
		if err != nil {
			return err
		}
		fmt.Printf("removed %s; agents lose it at their next start\n", e.Name)
		return syncAll(h, nil)
	case "enable":
		if len(args) < 2 {
			return errors.New("usage: sb skills enable <skill> <agent...|*>")
		}
		e, err := skills.Enable(h, args[0], args[1:])
		if err != nil {
			return err
		}
		fmt.Printf("%s now reaches %s (from their next start)\n", e.Name, whoText(e.Agents))
		return syncAll(h, nil)
	case "disable":
		if len(args) < 1 {
			return errors.New("usage: sb skills disable <skill> [agent...]")
		}
		e, err := skills.Disable(h, args[0], args[1:])
		if err != nil {
			return err
		}
		fmt.Printf("%s now reaches %s\n", e.Name, whoText(e.Agents))
		return syncAll(h, nil)
	case "sync":
		return syncAll(h, args)
	case "market", "marketplace", "markets":
		return cmdSkillsMarket(h, args)
	}
	return fmt.Errorf("unknown: sb skills %s\n%s", sub, skillsUsage)
}

func printAdded(r *skills.Result) {
	fmt.Printf("installed %s (%d files, %.1f KB) for %s\n", r.Entry.Name, r.Files, float64(r.Bytes)/1024, whoText(r.Entry.Agents))
	if len(r.Skipped) > 0 {
		fmt.Printf("skipped %d link(s) or special file(s): %s\n", len(r.Skipped), hive.Clean(strings.Join(r.Skipped, ", "), 300))
	}
}

// syncAll refreshes the skill folders of the named agents (none: all).
func syncAll(h *hive.Hive, names []string) error {
	if len(names) == 0 {
		names = h.Members()
	}
	for _, n := range names {
		s, err := skills.Sync(h, n)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", n, err)
			continue
		}
		if s.Wrote+s.Removed > 0 || len(s.Kept) > 0 {
			line := fmt.Sprintf("%s: %d skills (%d files written, %d removed)", n, len(s.Skills), s.Wrote, s.Removed)
			if len(s.Kept) > 0 {
				line += "; kept your edits to " + strings.Join(s.Kept, ", ")
			}
			fmt.Println(line)
		}
	}
	return nil
}

func cmdSkillsMarket(h *hive.Hive, args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list", "ls":
		for _, m := range skills.Markets(h) {
			state := "not fetched"
			if l := skills.Cached(h, m); l != nil {
				state = fmt.Sprintf("%d skills cached", len(l.Skills))
				if l.Stale {
					state += " (stale)"
				}
			}
			own := ""
			if m.Own {
				own = " (yours)"
			}
			fmt.Printf("%-24s %-50s %s%s\n", m.ID, hive.Clean(m.Label, 50), state, own)
		}
		return nil
	case "add":
		if len(args) < 1 {
			return errors.New("usage: sb skills market add <https://github.com/owner/repo[/tree/ref/path]> [label]")
		}
		m, err := skills.AddMarket(h, args[0], strings.Join(args[1:], " "))
		if err != nil {
			return err
		}
		fmt.Printf("added marketplace %s; browse it: sb skills market browse %s\n", m.ID, m.ID)
		return nil
	case "remove", "rm":
		if len(args) != 1 {
			return errors.New("usage: sb skills market remove <id>")
		}
		return skills.RemoveMarket(h, args[0])
	case "browse", "search":
		refresh, rest := flagBool(args, "--refresh")
		id := "catalog"
		if len(rest) > 0 {
			for _, m := range skills.Markets(h) {
				if m.ID == rest[0] {
					id, rest = rest[0], rest[1:]
					break
				}
			}
		}
		l, err := skills.Browse(h, id, refresh)
		if err != nil {
			return err
		}
		if l.Error != "" {
			fmt.Fprintf(os.Stderr, "refresh failed (%s): showing the cached listing\n", l.Error)
		}
		hits := skills.Search(l.Skills, strings.Join(rest, " "), 40)
		for _, c := range hits {
			fmt.Printf("%-28s %-14s %s\n", hive.Clean(c.Name, 28), hive.Clean(c.Owner, 14), hive.Clean(c.Description, 110))
		}
		fmt.Printf("%d of %d skills in %s · install: sb skills market install <name> --from %s\n", len(hits), len(l.Skills), id, id)
		return nil
	case "install":
		from, rest := flagVal(args, "--from")
		ag, rest := flagVal(rest, "--agents")
		if len(rest) != 1 {
			return errors.New("usage: sb skills market install <name> [--from id] [--agents a,b|*]")
		}
		var ls []*skills.Listing
		for _, m := range skills.Markets(h) {
			if from != "" && m.ID != from {
				continue
			}
			if l := skills.Cached(h, m); l != nil {
				ls = append(ls, l)
			} else if from != "" {
				l, err := skills.Browse(h, m.ID, false)
				if err != nil {
					return err
				}
				ls = append(ls, l)
			}
		}
		c, ok := skills.FindInListings(ls, rest[0])
		if !ok {
			return fmt.Errorf("%s is not in a browsed marketplace: run sb skills market browse [id] first", rest[0])
		}
		fmt.Printf("installing %s (%s) from %s\n", c.Name, c.Owner, c.URL)
		r, err := skills.Add(h, c.URL, skills.AddOpts{Agents: splitAgents(ag), Owner: c.Owner, Name: c.Name})
		if err != nil {
			return err
		}
		printAdded(r)
		return syncAll(h, nil)
	}
	return fmt.Errorf("unknown: sb skills market %s\n%s", sub, skillsUsage)
}
