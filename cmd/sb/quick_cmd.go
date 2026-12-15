package main

// sb quick (list, edit, check, path): the quick menu's ids and its config
// from a shell. sb shell: the pane a custom shell item runs in. And what
// an item does once its popup is gone (sb action quick-do).

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

func registerQuickCmds() {
	register("quick", "the quick menu (Alt+:): sb quick list [--agent NAME] | edit | check | path", cmdQuick)
	register("shell", "the pane of a quick menu shell item: runs SB_SHELL_CMD in SB_SHELL_CWD, then a shell", cmdShell)
}

func cmdQuick(args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "path":
		fmt.Println(quickConfigPath())
		return nil
	case "check":
		_, probs := loadQuickConfig()
		for _, p := range probs {
			fmt.Println(p)
		}
		if len(probs) > 0 {
			return fmt.Errorf("%d problem(s) in %s", len(probs), quickConfigPath())
		}
		fmt.Println(quickConfigPath() + ": ok")
		return nil
	case "edit":
		if err := ensureQuickFile(); err != nil {
			return err
		}
		ed := orDefaultStr(os.Getenv("VISUAL"), orDefaultStr(os.Getenv("EDITOR"), "vi"))
		cmd := exec.Command("/bin/sh", "-c", ed+` "$1"`, "sh", quickConfigPath())
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
		return cmdQuick([]string{"check"})
	case "list":
		fs := flag.NewFlagSet("quick list", flag.ContinueOnError)
		agent := fs.String("agent", "", "the focused agent to list for (default: the agent of this pane, if any)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		c, h, err := openHive()
		if err != nil {
			h = nil
		}
		target := *agent
		if target == "" && h != nil && os.Getenv("HERDR_PANE_ID") != "" {
			target = focusedAgent(c, h, pluginCtx{FocusedPaneID: os.Getenv("HERDR_PANE_ID")})
		}
		if target != "" && h != nil {
			if _, err := h.Role(target); err != nil {
				return fmt.Errorf("%s is not an agent of office %s", hive.Clean(target, 32), h.Name())
			}
		}
		m := newTUIModel(c, h, readPluginCtx(), false)
		for _, it := range m.quickItems(target) {
			fmt.Printf("%-30s %-14s %s\n", it.id, it.sec, it.title)
		}
		return nil
	}
	return errors.New("usage: sb quick list [--agent NAME] | edit | check | path")
}

// runQuickDo does what a quick menu item left for after its popup.
func runQuickDo(c *herdr.Client, p pluginCtx, spec string) error {
	var d quickDo
	if err := json.Unmarshal([]byte(spec), &d); err != nil {
		return fmt.Errorf("quick-do: %v", err)
	}
	try := func(method string, params map[string]any) error {
		err := c.Call(method, params, nil)
		for i := 0; err != nil && i < 20 && os.Getenv("SB_AFTER_POPUP") != ""; i++ {
			time.Sleep(100 * time.Millisecond) // the popup we come from is closing
			err = c.Call(method, params, nil)
		}
		return err
	}
	pane := orDefaultStr(d.Pane, p.FocusedPaneID)
	switch d.Kind {
	case "split": // the human's own shell, in a folder
		params := map[string]any{"direction": "right", "focus": true}
		if d.Cwd != "" {
			params["cwd"] = d.Cwd
		}
		if pane != "" {
			params["target_pane_id"] = pane
		}
		if len(d.Env) > 0 {
			params["env"] = d.Env
		}
		return try("pane.split", params)
	case "shell": // a command, then a shell: sb shell in a plugin pane
		env := map[string]string{"SB_SHELL_CWD": d.Cwd}
		for k, v := range d.Env {
			env[k] = v
		}
		params := map[string]any{"plugin_id": pluginID(), "entrypoint": "shell", "placement": "split", "direction": "right", "focus": true, "env": env}
		if d.Cwd != "" {
			params["cwd"] = d.Cwd
		}
		if pane != "" {
			params["target_pane_id"] = pane
		}
		if err := try("plugin.pane.open", params); err != nil {
			delete(params, "direction")
			delete(params, "target_pane_id")
			params["placement"] = "tab"
			return openPluginTab(c, params, orDefaultStr(d.Label, "shell"))
		}
		return nil
	case "view":
		var err error
		for i := 0; i < 20; i++ {
			if err = openViewer(c, d.Path); err == nil || os.Getenv("SB_AFTER_POPUP") == "" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		return err
	case "open":
		toast(c, "Open", openSystem(d.Path))
		return nil
	}
	return fmt.Errorf("quick-do: unknown kind %q", d.Kind)
}

// shellArgv: how sb shell runs a command (POSIX sh: expandShell quotes
// for it) and the shell that follows.
func shellArgv(cmd string) (run []string, then string) {
	then = os.Getenv("SHELL")
	if then == "" {
		then = "/bin/sh"
	}
	if strings.TrimSpace(cmd) == "" {
		return nil, then
	}
	return []string{"/bin/sh", "-c", cmd}, then
}

// cmdShell is the pane of a custom shell item: its command runs in the
// agent's folder with the placeholders' values in the environment, then
// the human's shell takes the pane (the output stays to read).
func cmdShell(args []string) error {
	if d := os.Getenv("SB_SHELL_CWD"); d != "" {
		if err := os.Chdir(d); err != nil {
			fmt.Fprintln(os.Stderr, "sb shell:", err)
		}
	}
	run, then := shellArgv(os.Getenv("SB_SHELL_CMD"))
	if run != nil {
		cmd := exec.Command(run[0], run[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			fmt.Fprintln(os.Stderr, "sb shell:", err)
			code = -1
		}
		fmt.Printf("\n\x1b[2m[exit %d] this pane is a shell now; exit closes it\x1b[0m\n", code)
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != "SB_SHELL_CMD" && k != "SB_SHELL_CWD" && k != "SB_SELECTION" {
			env = append(env, kv)
		}
	}
	return syscall.Exec(then, []string{then}, env)
}
