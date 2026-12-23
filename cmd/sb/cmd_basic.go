package main

import (
	"encoding/json"
	"fmt"
	"os"

	"scranton-branch-herdr/internal/herdr"
)

func registerAll() {
	register("ping", "check the herdr server answers on its socket", cmdPing)
	register("agents", "list herdr's live agents (JSON)", cmdAgents)
	registerAgentCmds()
	registerHiveCmds()
	registerHookCmds()
	registerMCPCmds()
	registerMiscCmds()
	registerUICmds()
	registerLinkCmds()
	registerRunCmds()
	registerManageCmds()
	registerKeysCmds()
	registerNotifyCmds()
	registerEditCmds()
	registerOfficeCmds()
	registerJobCmd()
	registerSkillsCmds()
	registerHireCmds()
	registerPhoneCmds()
	registerQuickCmds()
	registerQuickwinCmds() // doctor, worktrees
	registerMoveCmds()
	registerAwayCmds()
	registerReviewCmds()
}

func cmdPing(args []string) error {
	c := herdr.New()
	if err := c.Ping(); err != nil {
		return err
	}
	fmt.Println("ok", c.Socket)
	return nil
}

func cmdAgents(args []string) error {
	as, err := herdr.New().Agents()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(as)
}
