package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// cmdWorktrees is `sb worktrees [--prune] [--yes] [--json]`.
func cmdWorktrees(args []string) error {
	prune, yes, asJSON := false, false, false
	for _, a := range args {
		switch a {
		case "--prune":
			prune = true
		case "--yes", "-y":
			yes = true
		case "--json":
			asJSON = true
		default:
			return fmt.Errorf("usage: sb worktrees [--prune [--yes]] [--json]")
		}
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	list := office.ListWorktrees(h)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	printWorktrees(os.Stdout, h, list, time.Now())
	if !prune {
		return nil
	}
	return pruneWorktrees(os.Stdout, bufio.NewReader(os.Stdin), h, list, yes)
}

func printWorktrees(w io.Writer, h *hive.Hive, list []office.WorktreeInfo, now time.Time) {
	if len(list) == 0 {
		fmt.Fprintf(w, "office %s has no agent worktrees or sb/*/work branches\n", h.Name())
		return
	}
	fmt.Fprintf(w, "%-14s %-22s %-8s %-6s %-6s %-10s %s\n", "AGENT", "BRANCH", "MERGED", "DIRTY", "AHEAD", "LAST", "WORKTREE · REPO")
	prunable := 0
	for _, x := range list {
		agent := x.Agent
		if x.Fired {
			agent += " (fired)"
		}
		merged := map[bool]string{true: "yes", false: "no"}[x.Merged]
		dirty := map[bool]string{true: "yes", false: "-"}[x.Dirty]
		where := orDefaultStr(tilde(x.Path), "(branch only)") + " · " + tilde(x.Repo)
		if x.Err != "" {
			where += " · " + x.Err
		}
		fmt.Fprintf(w, "%-14s %-22s %-8s %-6s %-6d %-10s %s\n", hive.Clean(agent, 22), hive.Clean(x.Branch, 40), merged+" ("+hive.Clean(x.Base, 20)+")", dirty, x.Ahead, strings.TrimSuffix(ago(x.Last, now), " ago"), where)
		if x.Prunable() {
			prunable++
		}
	}
	if prunable > 0 {
		fmt.Fprintf(w, "\n%d can go (fired, merged, clean): sb worktrees --prune\n", prunable)
	}
}

// pruneWorktrees removes the prunable ones, after a y unless yes.
func pruneWorktrees(w io.Writer, in *bufio.Reader, h *hive.Hive, list []office.WorktreeInfo, yes bool) error {
	var todo []office.WorktreeInfo
	for _, x := range list {
		if x.Prunable() {
			todo = append(todo, x)
		}
	}
	if len(todo) == 0 {
		fmt.Fprintln(w, "\nnothing to prune: only worktrees of fired agents, merged and clean, are removed")
		return nil
	}
	fmt.Fprintln(w, "\nTo remove (worktree and branch; their commits are in the base):")
	for _, x := range todo {
		fmt.Fprintf(w, "  %s  %s  %s\n", x.Agent, x.Branch, orDefaultStr(x.Path, "(branch only)"))
	}
	if !yes {
		fmt.Fprint(w, "Remove them? y/N: ")
		l, ok := readLine(in)
		if !ok || !strings.EqualFold(strings.TrimSpace(l), "y") {
			fmt.Fprintln(w, "kept")
			return nil
		}
	}
	failed := 0
	for _, x := range todo {
		if err := office.PruneWorktree(h, x); err != nil {
			fmt.Fprintf(w, "  %s: %v\n", x.Agent, err)
			failed++
			continue
		}
		fmt.Fprintf(w, "  removed %s (%s)\n", x.Branch, x.Agent)
	}
	if failed > 0 {
		return fmt.Errorf("%d not removed", failed)
	}
	return nil
}
