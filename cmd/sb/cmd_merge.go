package main

// sb merge: the human lands an agent's worktree branch (agents cannot: they
// run sandboxed and never move the base or push). The merge is tried in a
// temporary worktree, conflicts are listed, the tests run on the result,
// and only then does the base move, or the branch go up as a pull request.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const mergeUsage = `usage: sb merge <agent> [--squash|--rebase|--pr] [--base BRANCH] [--test RUNNER|CMD] [--force] [--dry-run] [--cleanup|--keep] [--ask-description]
       sb merge requests            the orchestrator's waiting merge requests
       sb merge reject <agent>      drop one (god is told)
       sb merge overlaps            files two agent branches both change, and their conflicts
       sb merge pr-checks <agent>   the checks of the agent's pull request (gh) or merge request (glab)`

func registerReviewCmds() {
	register("merge", "land an agent's worktree branch: try it, test it, merge, squash, rebase or open a PR (sb merge <agent> --help)", cmdMerge)
	register("worktree", "agent worktrees: config (setup, teardown, .env template, ports) | setup | teardown | env | checkpoints | rollback <agent>", cmdWorktree)
}

// mergeTester is the --test: a runner the human defined (its secrets set),
// else a shell command; both run in the merged result.
func mergeTester(h *hive.Hive, spec string) office.TestFunc {
	if spec == "" {
		return nil
	}
	if r, ok := office.RunnerByName(h, spec); ok {
		return func(dir string) (bool, string, error) {
			res, err := connect.ExecRunner(h, r, office.RunnerPlace{Cwd: dir, Mode: "none"}, "")
			return err == nil && res.Exit == 0, res.Output, err
		}
	}
	return func(dir string) (bool, string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", spec)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return false, string(out), nil
		}
		return err == nil, string(out), err
	}
}

// finishMerge: after a landed merge, the linked cards are done and god
// hears of it; returns what was done.
func finishMerge(h *hive.Hive, r *office.MergeResult) []string {
	var out []string
	if r.Landed {
		if ids := office.FinishTasks(h, r.Agent, r.Branch); len(ids) > 0 {
			out = append(out, "task(s) done: "+strings.Join(ids, ", "))
		}
		office.CloseMergeRequest(h, r.Agent, fmt.Sprintf("the human merged %s into %s (%s)", r.Branch, r.Base, r.Mode))
	} else if r.PR != nil {
		office.CloseMergeRequest(h, r.Agent, "the human opened a pull request: "+r.PR.URL)
	}
	return out
}

func cmdMerge(args []string) error {
	if os.Getenv("SB_AGENT") != "" {
		return errors.New("agents do not merge: the human does (the orchestrator can file merge_request)")
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(mergeUsage)
		return nil
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	switch args[0] {
	case "requests":
		rs := office.MergeRequests(h)
		if len(rs) == 0 {
			fmt.Println("No merge request waiting.")
		}
		for _, r := range rs {
			fmt.Printf("%s  %s  by %s %s  %s\n", r.Agent, r.Mode, r.By, r.At.Local().Format("01-02 15:04"), r.Note)
		}
		return nil
	case "reject":
		if len(args) != 2 {
			return errors.New(mergeUsage)
		}
		office.CloseMergeRequest(h, args[1], "the human declined the merge request for "+args[1])
		fmt.Println("dropped; god hears of it")
		return nil
	case "overlaps":
		ov, told := office.CheckOverlaps(h)
		if len(ov) == 0 {
			fmt.Println("No two agent branches change the same file.")
		}
		for _, o := range ov {
			if len(o.Conflicts) > 0 {
				fmt.Printf("%s ↔ %s: CONFLICT in %s\n", o.A, o.B, strings.Join(o.Conflicts, ", "))
			} else {
				fmt.Printf("%s ↔ %s: both change %s (merges cleanly)\n", o.A, o.B, strings.Join(o.Files, ", "))
			}
		}
		if order := office.MergeOrder(h, ov); len(order) > 1 {
			fmt.Println("suggested merge order: " + strings.Join(order, ", then "))
		}
		if told > 0 {
			fmt.Printf("god was told of %d new conflict(s)\n", told)
		}
		return nil
	case "pr-checks":
		if len(args) != 2 {
			return errors.New(mergeUsage)
		}
		p := office.PollPR(h, args[1])
		if p == nil {
			return fmt.Errorf("%s has no open pull or merge request that sb can read", args[1])
		}
		fmt.Printf("%s  %s  %s\n", p.URL, p.Checks, p.Detail)
		return nil
	}
	o := office.MergeOpts{Agent: args[0]}
	cleanup, ask := "", false
	test := ""
	for i := 1; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--squash" || a == "--rebase" || a == "--pr" || a == "--merge":
			o.Mode = strings.TrimPrefix(a, "--")
		case (a == "--base" || a == "--test" || a == "--message" || a == "-m") && i+1 < len(args):
			i++
			switch a {
			case "--base":
				o.Base = args[i]
			case "--test":
				test = args[i]
			default:
				o.Message = args[i]
			}
		case a == "--force":
			o.Force = true
		case a == "--dry-run":
			o.DryRun = true
		case a == "--cleanup" || a == "--keep":
			cleanup = a
		case a == "--ask-description":
			ask = true
		default:
			return errors.New(mergeUsage)
		}
	}
	if _, err := h.Role(o.Agent); err != nil {
		return fmt.Errorf("no agent %s in this office", hive.Clean(o.Agent, 40))
	}
	if ask {
		id := office.AskPRDescription(h, o.Agent)
		fmt.Printf("asked %s for PR.md (message %s); run sb merge %s --pr once it answers\n", o.Agent, id, o.Agent)
		return nil
	}
	o.Test = mergeTester(h, test)
	if test != "" {
		fmt.Println("testing the merged result with: " + test)
	}
	r, err := office.Merge(h, o)
	for _, l := range office.MergeSummary(r, err) {
		fmt.Println(l)
	}
	if r != nil {
		for _, l := range finishMerge(h, r) {
			fmt.Println(l)
		}
	}
	if err != nil {
		if errors.Is(err, office.ErrTestsFailed) {
			return errors.New("nothing merged: the tests failed (--force merges anyway)")
		}
		if errors.Is(err, office.ErrConflicts) {
			return errors.New("nothing merged: resolve the conflicts first")
		}
		return err
	}
	if r.Landed && cleanup != "--keep" {
		yes := cleanup == "--cleanup"
		if !yes && ttyIn && ttyOut {
			fmt.Printf("Delete %s's worktree and branch %s now? [y/N] ", o.Agent, r.Branch)
			l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			yes = strings.HasPrefix(strings.ToLower(strings.TrimSpace(l)), "y")
		}
		if yes {
			if err := office.DeleteAgentBranch(h, o.Agent, false); err != nil {
				return fmt.Errorf("merged, but the worktree stays: %w", err)
			}
			fmt.Println("worktree and branch deleted")
		}
	}
	return nil
}
