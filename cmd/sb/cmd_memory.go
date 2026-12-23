package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/memory"
)

const memoryUsage = "usage: sb memory [status [--json] | search <query> | wake-up [agent] | add <text> | mine | condense [--on | --off | --set key=value... | --reset | <agent>] | download-model]"

// runMemory is `sb memory`: the shared memory from a terminal (and the
// background mine pass the router starts).
func runMemory(args []string) error {
	if len(args) == 0 && !plainUI() {
		return popupTUI("memory", "", "")
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return memoryPopup(h)
	}
	switch args[0] {
	case "status":
		st := memory.GetStatus(h.Root)
		if len(args) > 1 && args[1] == "--json" {
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		printMemoryStatus(st)
		return nil
	case "search":
		return showMemory(h, strings.Join(args[1:], " "))
	case "wake-up":
		text, err := memoryWakeupText(h.Root, strings.Join(args[1:], " "))
		for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			fmt.Println(hive.Clean(l, 2000)) // agents wrote it
		}
		return err
	case "add":
		m, err := memory.Open(memory.Path(h.Root))
		if err != nil {
			return err
		}
		defer m.Close()
		id, err := m.Remember("human", strings.Join(args[1:], " "), "")
		if err == nil {
			fmt.Printf("remembered #%d\n", id)
		}
		return err
	case "mine":
		quiet := len(args) > 1 && args[1] == "--quiet"
		rep, err := memory.MinePass(h, memory.OpenPalace(h.Root))
		if quiet {
			return nil // the router's background pass: the state file has the outcome
		}
		if err != nil {
			return err
		}
		fmt.Printf("mined: %s\nunchanged: %s\nreaped %d quarantined segment(s); next pass %s\n",
			orDash(rep.Mined), orDash(rep.Unchanged), rep.Reaped, rep.Next.Local().Format("15:04"))
		for w, e := range rep.Errors {
			fmt.Printf("error in %s: %s\n", w, hive.Clean(e, 300))
		}
		if len(rep.Errors) > 0 {
			return errors.New("not everything was indexed")
		}
		return nil
	case "condense":
		return condenseMemory(h, args[1:])
	case "download-model":
		p := memory.OpenPalace(h.Root)
		if !p.Installed() {
			return errors.New("mempalace is not installed: pipx install mempalace (or uv tool install mempalace), then run this again")
		}
		fmt.Printf("downloading the %s embedding model with %s (the one time mempalace goes online)…\n", p.Model, p.Bin)
		if err := p.DownloadModel(); err != nil {
			return err
		}
		fmt.Println("model ready; the office's palace is mined at the next routing pass (or now: sb memory mine)")
		return nil
	}
	return errors.New(memoryUsage)
}

// condenseMemory is `sb memory condense`: the state, the office's switch and
// settings, one agent now, or (--quiet) the pass the router starts.
func condenseMemory(h *hive.Hive, args []string) error {
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	switch arg {
	case "--quiet":
		memory.CondensePass(h)
		return nil
	case "--on", "--off":
		if err := memory.TurnCondense(h, arg == "--on"); err != nil {
			return err
		}
		printCondense(h)
		return nil
	case "--reset":
		if err := memory.ResetCondense(h); err != nil {
			return err
		}
		printCondense(h)
		return nil
	case "--set":
		kv, err := parseKV(slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--set" }), "set")
		if err != nil {
			return err
		}
		if len(kv) == 0 {
			return fmt.Errorf("usage: sb memory condense --set key=value...; settings: %s", strings.Join(memory.CondenseKeys, ", "))
		}
		if err := memory.SetCondense(h, kv); err != nil {
			return err
		}
		printCondense(h)
		return nil
	case "":
		printCondense(h)
		return nil
	}
	if _, err := h.Role(arg); err != nil {
		return fmt.Errorf("%s: not an agent of this office", hive.Clean(arg, 40))
	}
	r := memory.Condense(h, arg)
	cost := ""
	if r.USD > 0 {
		cost = fmt.Sprintf(" (the call cost $%.4f)", r.USD)
	}
	if !r.Done {
		return fmt.Errorf("%s: memory.md left as it was: %s%s%s", arg, r.Reason, map[bool]string{true: ": " + r.Detail}[r.Detail != ""], cost)
	}
	fmt.Printf("%s: memory.md went from %d to %d bytes%s\nthe old one: %s\n", arg, r.OldBytes, r.NewBytes, cost, r.Backup)
	return nil
}

func printCondense(h *hive.Hive) {
	s := memory.Settings(h)
	if s.On {
		fmt.Printf("condensing is on: when an agent's memory.md passes %d KB (or %d sections), a headless claude (%s) summarizes all but its newest %d sections. Checked every %d minutes. It spends your tokens; each call is in log.jsonl with its cost.\nturn it off: sb memory condense --off\n", s.OverKB, s.Sections, s.Model, s.Keep, s.Every)
	} else {
		fmt.Println("condensing is off. Turn it on: sb memory condense --on (it spends your tokens), or condense one agent now: sb memory condense <agent>")
	}
	fmt.Println("settings (--set key=value, --reset): " + s.String())
}

func orDash(s []string) string {
	if len(s) == 0 {
		return "-"
	}
	return strings.Join(s, ", ")
}

func printMemoryStatus(st memory.Status) {
	fmt.Printf("mode:    %s\n", st.Label)
	fmt.Printf("items:   %d remembered (memory.db)\n", st.Items)
	if st.Bin == "" {
		fmt.Println("palace:  mempalace not found (PATH, ~/.local/bin, uv/pipx tool folders, SB_MEMPALACE)")
		fmt.Println("         install: pipx install mempalace   or   uv tool install mempalace")
		fmt.Println("         then:    sb memory download-model")
		return
	}
	fmt.Printf("cli:     %s\n", st.Bin)
	fmt.Printf("model:   %s (%s)\n", st.Model, map[bool]string{true: "on disk", false: "not downloaded: sb memory download-model"}[st.ModelReady])
	fmt.Printf("palace:  %s%s\n", st.Palace, map[bool]string{true: "", false: " (not built yet)"}[st.PalaceExists])
	if !st.LastMine.IsZero() {
		fmt.Printf("mined:   %s; next pass after %s\n", st.LastMine.Local().Format("2006-01-02 15:04"), st.NextMine.Local().Format("15:04"))
	}
	fmt.Println("index:  ", st.IndexLine())
}

// showMemory prints a search (newest items for an empty query), cleaned:
// agents wrote it.
func showMemory(h *hive.Hive, q string) error {
	ans, err := memory.Query(h.Root, q, 20)
	if err != nil {
		return err
	}
	printf("\x1b[2m[%s]\x1b[0m\n", ans.Label)
	if ans.Note != "" {
		printf("\x1b[2m(semantic search failed: %s)\x1b[0m\n", hive.Clean(ans.Note, 200))
	}
	if len(ans.Items) == 0 {
		fmt.Println("  (nothing)")
	}
	for _, it := range ans.Items {
		txt := it.Text
		if it.Snippet != "" {
			txt = it.Snippet
		}
		id := "      "
		if it.ID > 0 {
			id = fmt.Sprintf("#%-5d", it.ID)
		}
		src := ""
		if it.Source != "" && it.Source != "memory.db" {
			src = " \x1b[2m" + hive.Clean(it.Source, 80) + "\x1b[0m"
		}
		printf("  \x1b[33m%s\x1b[0m %s %s%s: %s\n", id, hive.Clean(day(it.Created), 10), hive.Clean(it.Agent, 32), src, hive.Clean(strings.ReplaceAll(txt, "\n", " "), 300))
	}
	return nil
}

// memoryPopup: type a query; "+ text" adds; an empty line or Esc closes.
func memoryPopup(h *hive.Hive) error {
	st := memory.GetStatus(h.Root)
	printf("\x1b[1mShared memory\x1b[0m (%d items, %s). Type words to search, \"+ text\" to add; empty line or Esc closes.\n", st.Items, st.Label)
	_ = showMemory(h, "")
	r := bufio.NewReader(os.Stdin)
	for {
		printf("\n\x1b[1msearch>\x1b[0m ")
		line, ok := readLine(r)
		if !ok {
			return nil
		}
		if strings.HasPrefix(line, "+") {
			text := strings.TrimSpace(line[1:])
			if text == "" {
				fmt.Println("  nothing to remember: \"+ text\"")
				continue
			}
			if msg, err := rememberFor(h, "human", text, ""); err != nil {
				fmt.Println("  not remembered:", err)
			} else {
				fmt.Println("  " + msg)
			}
			continue
		}
		start := time.Now()
		if err := showMemory(h, line); err != nil {
			fmt.Println("error:", err)
		} else if d := time.Since(start); d > 2*time.Second {
			printf("\x1b[2m(%.1fs)\x1b[0m\n", d.Seconds())
		}
	}
}
