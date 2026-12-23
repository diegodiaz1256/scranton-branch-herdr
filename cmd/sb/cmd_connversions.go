package main

// The versions connectors run: pinned when added, moved only by the human
// (connect/pin.go).

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/connect"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

// latestVersion asks the package registry (tests replace it).
var latestVersion = connect.Latest

// pinNew pins a new connector to the newest version there is now. Without
// an answer from the registry it stays as it is, and note says so.
func pinNew(c office.Connector) (_ office.Connector, note string) {
	p, ok := connect.PackageOf(c)
	if !ok || p.Pinned() {
		return c, ""
	}
	v, err := latestVersion(p, 20*time.Second)
	if err == nil {
		if d, e := connect.WithVersion(c, v); e == nil {
			return d, "pinned to " + p.Name + " " + v
		} else {
			err = e
		}
	}
	return c, "not pinned to a version (" + hive.Clean(err.Error(), 120) + "): it runs its newest one each time"
}

func connectorVersions(h *hive.Hive, m map[string]office.Connector, out io.Writer) error {
	type row struct {
		id     string
		p      connect.Package
		latest string
		err    error
	}
	var rows []*row
	var wg sync.WaitGroup
	for _, id := range office.ConnectorIDs(m) {
		p, ok := connect.PackageOf(m[id])
		if !ok {
			continue
		}
		r := &row{id: id, p: p}
		rows = append(rows, r)
		wg.Add(1)
		go func() { defer wg.Done(); r.latest, r.err = latestVersion(p, 30*time.Second) }()
	}
	wg.Wait()
	if len(rows) == 0 {
		fmt.Fprintln(out, "No connector runs an npx or uvx package.")
	}
	for _, r := range rows {
		now, what := r.p.Version, ""
		switch {
		case !r.p.Pinned():
			now, what = "newest", "not pinned: sb connectors update "+r.id
		case r.err != nil:
		case r.latest == now:
			what = "up to date"
		default:
			what = strings.TrimSpace("newer: "+r.latest+" "+map[string]string{"major": "(a big step)", "older": "(older than yours)"}[connect.VersionJump(now, r.latest)]) + "   sb connectors update " + r.id
		}
		if r.err != nil {
			what = strings.TrimSpace(what + " (" + hive.Clean(r.err.Error(), 120) + ")")
		}
		fmt.Fprintf(out, "%-16s %-40s %-12s %s\n", r.id, r.p.Name, now, what)
	}
	return nil
}

// versionWarning is what the human reads before a connector moves.
func versionWarning(id string, p connect.Package, to string) string {
	from := "its newest version each time"
	if p.Pinned() {
		from = p.Version
	}
	s := fmt.Sprintf("%s: %s, from %s to %s. New code of its authors will run with this connector's key", id, p.Name, from, to)
	switch {
	case !p.Pinned():
		s += ", and always that same version from now on"
	case connect.VersionJump(p.Version, to) == "major":
		s += ". It is a big step: tools and settings may have changed or gone, read its release notes first"
	case connect.VersionJump(p.Version, to) == "older":
		s += ". It is OLDER than the one you run"
	}
	return s + "."
}

// moveVersion saves the new version and tests it; one that fails where the
// old one worked goes back.
func moveVersion(h *hive.Hive, id string, c office.Connector, to string) (string, error) {
	d, err := connect.WithVersion(c, to)
	if err != nil {
		return "", err
	}
	was, tested := connect.LoadStatus(h)[id]
	if err := saveConnector(h, id, &d); err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": "connector-version", "connector": id, "to": to})
	st := connect.Test(h, id, 90*time.Second)
	if st.OK {
		return id + " runs " + to + ": " + hive.Clean(st.Msg, 200), nil
	}
	if tested && !was.OK {
		return "", fmt.Errorf("%s is at %s, and still fails as before: %s", id, to, hive.Clean(st.Msg, 200))
	}
	if err := saveConnector(h, id, &c); err != nil {
		return "", err
	}
	h.Log(map[string]any{"kind": "connector-version", "connector": id, "back": true})
	return "", fmt.Errorf("%s %s fails its test, so the one from before is back: %s", id, to, hive.Clean(st.Msg, 200))
}

func connectorUpdate(h *hive.Hive, id string, c office.Connector, to string, yes bool, out io.Writer) error {
	p, ok := connect.PackageOf(c)
	if !ok {
		return fmt.Errorf("%s does not run an npx or uvx package: it has no version to move", id)
	}
	if to == "" {
		var err error
		if to, err = latestVersion(p, 30*time.Second); err != nil {
			return fmt.Errorf("%v (or give the version: sb connectors update %s 1.2.3)", err, id)
		}
	}
	if p.Version == to {
		fmt.Fprintf(out, "%s runs %s already\n", id, to)
		return nil
	}
	if _, err := connect.WithVersion(c, to); err != nil {
		return err
	}
	fmt.Fprintln(out, versionWarning(id, p, to))
	if !yes {
		if !ttyIn {
			return errors.New("nothing changed: add --yes to do it")
		}
		fmt.Fprint(out, "Move it? [y/N] ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if l := strings.ToLower(strings.TrimSpace(line)); l != "y" && l != "yes" {
			return errors.New("nothing changed")
		}
	}
	msg, err := moveVersion(h, id, c, to)
	if err == nil {
		fmt.Fprintln(out, msg)
	}
	return err
}

// connVersionMsg is the registry's answer for the dashboard's u.
type connVersionMsg struct {
	id  string
	c   office.Connector
	to  string
	err error
}

func (m *tuiModel) checkConnVersion(id string, c office.Connector) tea.Cmd {
	p, ok := connect.PackageOf(c)
	if !ok {
		m.status = id + " does not run an npx or uvx package: it has no version to move"
		return nil
	}
	m.status = "asking for the newest " + p.Name + "…"
	return m.jobs.track(func() tea.Msg {
		v, err := latestVersion(p, 30*time.Second)
		return connVersionMsg{id, c, v, err}
	})
}

func (m *tuiModel) connVersion(msg connVersionMsg) {
	p, _ := connect.PackageOf(msg.c)
	m.status, m.bad = "", false
	switch {
	case msg.err != nil:
		m.status, m.bad = msg.id+": "+hive.Clean(msg.err.Error(), 200), true
	case p.Version == msg.to:
		m.status = msg.id + " runs the newest version, " + msg.to
	case m.modal == nil:
		m.modal = newConfirm("Version of "+hive.Clean(msg.id, 40), versionWarning(msg.id, p, msg.to)+" It is tested, and goes back if it fails.", func(m *tuiModel) tea.Cmd {
			m.status = "moving " + msg.id + " to " + msg.to + "…"
			return m.run(func() statusMsg {
				s, err := moveVersion(m.h, msg.id, msg.c, msg.to)
				if err != nil {
					return failed(err.Error())
				}
				return statusMsg{text: s, reload: true}
			})
		})
		m.modal.ok = "Move to " + msg.to
	}
}
