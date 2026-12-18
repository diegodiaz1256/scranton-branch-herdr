package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

const configUsage = `usage: sb config
  get ca_bundle [--global]          the CA bundle in force (the office's, else the global one)
  set ca_bundle PATH [--global]     trust this PEM's CA(s) in connectors, the REST broker, triggers and agents
  unset ca_bundle [--global]
  get approvals                     where workers' permission prompts go
  set approvals human|orchestrator  human (default): your queue (dashboard, toast, sb jump, phone)
                                    and the worker's pane; orchestrator: also a dialog in god's session
The bundle is copied when set: set it again after the file changes.`

func init() {
	register("config", "office settings with no other home: ca_bundle (sb config get|set|unset ca_bundle [PATH] [--global])", cmdConfig)
}

func cmdConfig(args []string) error {
	if len(args) == 0 {
		args = []string{"get", "ca_bundle"}
	}
	sub := args[0]
	fs := flag.NewFlagSet("config "+sub, flag.ContinueOnError)
	global := fs.Bool("global", false, "every office without its own setting")
	words, err := parseMixed(fs, args[1:])
	if err != nil {
		return err
	}
	if len(words) > 0 && words[0] == "approvals" {
		_, h, err := openHive()
		if err != nil {
			return err
		}
		return configApprovals(os.Stdout, h, sub, words[1:])
	}
	if len(words) == 0 || words[0] != "ca_bundle" {
		if sub == "help" || sub == "-h" || sub == "--help" {
			fmt.Println(configUsage)
			return nil
		}
		return errors.New(configUsage)
	}
	var h *hive.Hive
	if !*global {
		if _, h, err = openHive(); err != nil {
			return fmt.Errorf("%v (or --global)", err)
		}
	}
	return configCA(os.Stdout, h, sub, words[1:])
}

// configCA runs get, set or unset of ca_bundle (h nil: the global one).
func configCA(out io.Writer, h *hive.Hive, sub string, words []string) error {
	scope := "this office"
	if h == nil {
		scope = "every office without its own"
	}
	switch sub {
	case "set":
		if len(words) != 1 {
			return errors.New("usage: sb config set ca_bundle PATH [--global]")
		}
		info, err := office.SetCABundle(h, words[0])
		if err != nil {
			return err
		}
		if h != nil {
			h.Log(map[string]any{"kind": "ca-bundle-set", "certs": len(info.Certs)})
		}
		fmt.Fprintf(out, "CA bundle for %s: %d certificate(s) from %s\n", scope, len(info.Certs), info.Source)
		fmt.Fprint(out, caDetail(info))
		fmt.Fprintln(out, "Connector servers running through the gateway restart with it on their next call; agents get it on their next start.")
		return nil
	case "unset":
		if err := office.ClearCABundle(h); err != nil {
			return err
		}
		if h != nil {
			h.Log(map[string]any{"kind": "ca-bundle-unset"})
		}
		fmt.Fprintf(out, "no CA bundle of its own for %s\n", scope)
		if h != nil {
			if info, ok := office.CurrentCA(h); ok {
				fmt.Fprintf(out, "the global one is in force: %s\n", info.Source)
			}
		}
		return nil
	case "get":
		info, ok := office.CurrentCA(h)
		if !ok {
			if _, _, set := office.CABundleSetting(h); set {
				return errors.New("a CA bundle is set but its copy is missing or changed: set it again (sb config set ca_bundle PATH)")
			}
			fmt.Fprintf(out, "no CA bundle (%s): the system's roots only. Connector servers still get NODE_USE_SYSTEM_CA=1 and UV_NATIVE_TLS=1.\n", scope)
			return nil
		}
		fmt.Fprintf(out, "CA bundle (%s setting): %d certificate(s) from %s\n", info.Scope, len(info.Certs), info.Source)
		fmt.Fprint(out, caDetail(info))
		return nil
	}
	return errors.New(configUsage)
}

func caDetail(info office.CAInfo) string {
	var b strings.Builder
	now := time.Now()
	for _, c := range info.Certs {
		note := ""
		switch {
		case now.After(c.NotAfter):
			note = "  EXPIRED"
		case !c.IsCA:
			note = "  (not a CA certificate: it trusts only that one server)"
		}
		fmt.Fprintf(&b, "  %s · until %s%s\n", hive.Clean(c.Subject.String(), 120), c.NotAfter.Format("2006-01-02"), note)
	}
	sys := info.System
	if sys == "" {
		sys = "none found: the merged file has the bundle only"
	}
	fmt.Fprintf(&b, "  NODE_EXTRA_CA_CERTS  %s\n  SSL_CERT_FILE, REQUESTS_CA_BUNDLE, CURL_CA_BUNDLE, GIT_SSL_CAINFO  %s (system roots: %s)\n", info.PEM, info.Merged, sys)
	return b.String()
}

// configApprovals gets or sets where workers' permission prompts go.
func configApprovals(out io.Writer, h *hive.Hive, sub string, words []string) error {
	switch {
	case sub == "get" && len(words) == 0:
	case sub == "set" && len(words) == 1 && (words[0] == office.ApprovalsHuman || words[0] == office.ApprovalsOrchestrator):
		v := words[0]
		if v == office.ApprovalsHuman {
			v = "" // the default
		}
		if err := h.UpdateOffice(func(o *hive.Office) { o.Approvals = v }); err != nil {
			return err
		}
		h.Log(map[string]any{"kind": "config", "key": "approvals", "value": words[0]})
	case sub == "unset" && len(words) == 0:
		if err := h.UpdateOffice(func(o *hive.Office) { o.Approvals = "" }); err != nil {
			return err
		}
	default:
		return errors.New("usage: sb config get approvals | set approvals human|orchestrator | unset approvals")
	}
	if office.ApprovalsMode(h) == office.ApprovalsOrchestrator {
		fmt.Fprintln(out, "approvals: orchestrator (your queue and the worker's pane, and a dialog in the orchestrator's session; the first answer closes the others)")
	} else {
		fmt.Fprintln(out, "approvals: human (your queue: the dashboard's approvals, a toast, sb jump, the phone; and the worker's own pane; the orchestrator is not asked)")
	}
	return nil
}
