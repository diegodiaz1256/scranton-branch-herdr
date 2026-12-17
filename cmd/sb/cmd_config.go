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
