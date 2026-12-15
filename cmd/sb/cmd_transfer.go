package main

// sb office export / import: move an office to or from the original
// Scranton Branch app (or another sb) as one .sboffice file
// (internal/transfer has the format). Import also reads the app's own
// offices straight from its disk (read only), with a picker.

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/transfer"
)

func cmdOfficeTransfer(sub string, args []string) error {
	s := office.Session(herdr.New())
	if sub == "export" {
		return officeExport(s, args)
	}
	return officeImport(s, args)
}

// splitArgs: positional args and flags in any order.
func splitArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) > 0 {
			pos = append(pos, args[0])
			args = args[1:]
		}
	}
	return pos, nil
}

func officeExport(s string, args []string) error {
	fs := flag.NewFlagSet("office export", flag.ContinueOnError)
	out := fs.String("o", "", "the file to write (default ./<name>"+transfer.Ext+")")
	pos, err := splitArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: sb office export <name> [-o FILE]")
	}
	name := pos[0]
	if !hive.OfficeExists(s, name) {
		return fmt.Errorf("no office %q (sb office list)", name)
	}
	file := *out
	if file == "" {
		file = name + transfer.Ext
	}
	m, warns, err := exportOffice(s, name, file)
	if err != nil {
		return err
	}
	for _, w := range warns {
		fmt.Println("  note:", w)
	}
	fmt.Printf("exported office %s (%d agent(s)) to %s\n", name, len(m.Agents), file)
	if len(m.RequiredSecrets) > 0 {
		fmt.Printf("  secrets NOT included (set them where you import it): %s\n", strings.Join(m.RequiredSecrets, ", "))
	}
	return nil
}

// exportOffice writes the office to file, whole or not at all.
func exportOffice(s, name, file string) (*transfer.Manifest, []string, error) {
	tmp := file + ".part"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nil, err
	}
	m, warns, err := transfer.ExportPlugin(&hive.Hive{Root: hive.OfficeRoot(s, name)}, f, version)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		os.Remove(tmp)
		return nil, nil, err
	}
	return m, warns, nil
}

// importOffice imports src (an exported file, or an app office's folder),
// or app itself (one of the app's offices on this machine).
func importOffice(app *transfer.AppOffice, src string, opts transfer.ImportOpts) (*transfer.ImportResult, []string, error) {
	if app == nil {
		st, err := os.Stat(src)
		if err != nil {
			return nil, nil, err
		}
		if !st.IsDir() {
			res, err := transfer.ImportFile(src, opts)
			return res, nil, err
		}
		if app, err = appOfficeAt(src); err != nil {
			return nil, nil, err
		}
	}
	return transfer.ImportAppOffice(*app, opts, version)
}

func officeImport(s string, args []string) error {
	fs := flag.NewFlagSet("office import", flag.ContinueOnError)
	name := fs.String("name", "", "the new office's name (default: the file's)")
	project := fs.String("project", "", "its project folder on this machine (default: the file's, mapped)")
	fromApp := fs.Bool("app", false, "pick one of the Scranton Branch app's offices on this machine")
	large := fs.Bool("include-large", false, "bring every file, whatever its size (default: files over 32 MiB, or past 256 MiB in all, are left out and listed)")
	noResearch := fs.Bool("no-research", false, "leave the office's research folder out")
	pos, err := splitArgs(fs, args)
	if err != nil {
		return err
	}
	if *project != "" {
		*project = expandPath(*project, "")
	}
	opts := transfer.ImportOpts{Session: s, Name: *name, Project: *project, IncludeLarge: *large, NoResearch: *noResearch}
	if len(pos) > 1 {
		return errors.New("usage: sb office import <file.sboffice | app-office-folder> [--name N] [--project DIR] [--include-large] [--no-research] | sb office import --app")
	}
	var app *transfer.AppOffice
	src := ""
	if len(pos) == 0 || *fromApp {
		if app, err = pickAppOffice(pos); err != nil {
			return err
		}
	} else {
		src = expandPath(pos[0], "")
	}
	res, warns, err := importOffice(app, src, opts)
	if err != nil {
		return err
	}
	for _, w := range append(warns, res.Warnings...) {
		fmt.Println("  note:", w)
	}
	fmt.Printf("imported office %s (%s), %d agent(s), all offline:\n", res.Office, res.Root, len(res.Agents))
	for from, to := range res.Agents {
		if from != to {
			fmt.Printf("  %s -> %s\n", from, to)
		}
	}
	if len(res.RequiredSecrets) > 0 {
		fmt.Printf("  secrets to set here: %s\n", strings.Join(res.RequiredSecrets, ", "))
	}
	if len(res.Skipped) > 0 {
		fmt.Printf("  left out for their size (sb office import --include-large brings them):\n")
		for _, l := range skippedLines(res.Skipped, 50) {
			fmt.Println("   ", l)
		}
	}
	fmt.Printf("open it with: sb office open %s\n", res.Office)
	return nil
}

// skippedLines lists files left out (path, size, why), at most n, then a
// total for the rest.
func skippedLines(sk []transfer.Skipped, n int) []string {
	var out []string
	var rest int64
	for i, s := range sk {
		if i < n {
			out = append(out, s.String())
		} else {
			rest += s.Size
		}
	}
	if len(sk) > n {
		out = append(out, fmt.Sprintf("… and %d more (%s)", len(sk)-n, transfer.HumanSize(rest)))
	}
	return out
}

// appOfficeAt: the app office in dir (its folder, or its hive folder).
func appOfficeAt(dir string) (*transfer.AppOffice, error) {
	abs, _ := filepath.Abs(dir)
	if filepath.Base(abs) == "hive" {
		if _, err := os.Stat(filepath.Join(abs, "registry.json")); err == nil {
			abs = filepath.Dir(abs)
		}
	}
	if _, err := os.Stat(filepath.Join(abs, "hive", "registry.json")); err != nil {
		return nil, fmt.Errorf("%s is not a Scranton Branch app office (no hive/registry.json)", dir)
	}
	for _, o := range transfer.ListAppOffices() {
		if filepath.Clean(o.Local) == abs {
			return &o, nil
		}
	}
	// Not one the app lists here: its settings (engines, caps) are unknown.
	return &transfer.AppOffice{Name: filepath.Base(abs), Home: abs, Local: abs}, nil
}

// pickAppOffice lists the app's offices and asks which one (a number or
// name may also come as the argument).
func pickAppOffice(pos []string) (*transfer.AppOffice, error) {
	list := transfer.ListAppOffices()
	if len(list) == 0 {
		return nil, errors.New("no Scranton Branch app offices found on this machine (SB_APP_DATA sets the app's data folder)")
	}
	choice := ""
	if len(pos) > 0 {
		choice = pos[0]
	} else {
		fmt.Println("Scranton Branch app offices on this machine:")
		for i, o := range list {
			used := "unknown"
			if !o.LastUsed.IsZero() {
				used = o.LastUsed.Local().Format("2006-01-02 15:04")
			}
			fmt.Printf(" %d) %-20s %2d agent(s)  last used %s  %s\n", i+1, hive.Clean(o.Name, 32), o.Agents, used, hive.Clean(o.Home, 80))
		}
		fmt.Print("Number or name to import (Enter cancels): ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		choice = strings.TrimSpace(line)
		if choice == "" {
			return nil, errors.New("cancelled")
		}
	}
	if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(list) {
		return &list[n-1], nil
	}
	for i := range list {
		if strings.EqualFold(list[i].Name, choice) {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("no app office %q", choice)
}
