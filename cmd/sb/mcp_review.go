package main

// The orchestrator's review tools: read an agent's branch (branch_diff).
// Read only; merging stays the human's.

import (
	"fmt"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/mcp"
	"scranton-branch-herdr/internal/office"
)

// branchDiffLimit caps what branch_diff returns (bytes).
const branchDiffLimit = 60000

func reviewTools(c *herdr.Client, h *hive.Hive, self string) []mcp.Tool {
	worker := func(a map[string]any) (string, error) {
		n := str(a, "agent")
		if _, err := h.Role(n); err != nil {
			return "", fmt.Errorf("%s is not an agent of this office (hive_roster lists them)", hive.Clean(n, 40))
		}
		if office.Worktree(h, n) == "" {
			return "", fmt.Errorf("%s does not work in a worktree: there is no branch to read", n)
		}
		return n, nil
	}
	return []mcp.Tool{
		{Name: "branch_diff", Description: "Read an agent's work in its worktree branch against the base it was cut from: commits ahead and behind, the changed files with line counts (uncommitted ones marked), and the diff (cut at 60 KB; stat_only for the summary alone). Read only.",
			InputSchema: mcp.Obj([]string{"agent"}, map[string]any{"agent": mcp.Str("the agent whose branch to read"), "stat_only": mcp.Bool("only the summary and the file list (optional)")}),
			Handler: func(a map[string]any) (string, error) {
				n, err := worker(a)
				if err != nil {
					return "", err
				}
				return office.BranchDiffText(h, n, "", a["stat_only"] == true, branchDiffLimit)
			}},
		mergeRequestTool(h, self, worker),
	}
}

// mergeRequestTool: god asks the human to merge a worker's branch. It only
// files the request; the human approves it in the dashboard (Changes, m).
func mergeRequestTool(h *hive.Hive, self string, worker func(map[string]any) (string, error)) mcp.Tool {
	return mcp.Tool{Name: "merge_request", Description: "Ask the human to merge an agent's worktree branch (you never merge: the human approves it in the dashboard's Changes view, runs the tests and lands it). mode: merge (a merge commit), squash, rebase, or pr (push it and open a pull request). Read it first with branch_diff; one request per agent, a new one replaces the old.",
		InputSchema: mcp.Obj([]string{"agent"}, map[string]any{"agent": mcp.Str("the agent whose branch to merge"),
			"mode": map[string]any{"type": "string", "enum": office.MergeModes, "description": "merge (default), squash, rebase or pr"},
			"note": mcp.Str("why it is ready, what to check (optional)")}),
		Handler: func(a map[string]any) (string, error) {
			n, err := worker(a)
			if err != nil {
				return "", err
			}
			if err := office.FileMergeRequest(h, self, office.MergeRequest{Agent: n, Mode: str(a, "mode"), Note: str(a, "note")}); err != nil {
				return "", err
			}
			h.Log(map[string]any{"kind": "merge-request", "agent": n, "by": self})
			return "Merge request filed. The human reviews and merges it from the dashboard; you hear how it ended by mail. Do not merge or push yourself.", nil
		}}
}
