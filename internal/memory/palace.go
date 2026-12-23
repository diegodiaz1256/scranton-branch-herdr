package memory

// Semantic memory through the MemPalace CLI, ported from Scranton Branch's
// src/main/memory.ts. One palace per office (hive/palace). sb is its only
// writer: agents never run `mempalace mine`; the router mines their
// folders and research/ (mine.go) outside every sandbox, and agents reach
// the palace through the sb MCP server (memory_search). Without the CLI,
// or without its embedding model on disk, everything falls back to the
// keyword index (memory.db, FTS5) and says so.
//
//	recall : mempalace search "<q>" --results N [--wing w]
//	store  : mempalace mine <dir> --wing <id> --agent <id>
//
// mempalace never goes online by itself (OFFLINE_ENV): the model is
// fetched only by `sb memory download-model`, which the human runs.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Hit is one result of `mempalace search` (it prints text, not JSON).
type Hit struct {
	Wing, Room, Source string
	Score              float64
	Text               string
}

// Palace is the office's semantic store.
type Palace struct {
	Bin   string // the mempalace CLI ("" = not installed)
	Path  string // hive/palace
	Model string // minilm (default) | embeddinggemma
}

// PalacePath is hive/palace.
func PalacePath(hiveRoot string) string { return filepath.Join(hiveRoot, "palace") }

// offlineEnv: without these the Hugging Face library checks for a newer
// model on every load (each search, each mine): slower, and a failure with
// no network.
var offlineEnv = []string{"HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1"}

// modelDirs: where each model lives once downloaded, under $HOME.
var modelDirs = map[string][]string{
	"embeddinggemma": {".cache", "huggingface", "hub", "models--onnx-community--embeddinggemma-300m-ONNX", "snapshots"},
	"minilm":         {".cache", "chroma", "onnx_models", "all-MiniLM-L6-v2"},
}

// FindBin resolves the mempalace CLI: SB_MEMPALACE (a path, or "off"),
// PATH, then where pipx, uv and Homebrew put it (a herdr plugin often runs
// with a short PATH, so the usual folders are probed too).
func FindBin() string {
	switch v := strings.TrimSpace(os.Getenv("SB_MEMPALACE")); strings.ToLower(v) {
	case "":
	case "off", "none", "0", "false":
		return ""
	default:
		if isExec(v) {
			return v
		}
		return ""
	}
	if p, err := exec.LookPath("mempalace"); err == nil {
		if a, err := filepath.Abs(p); err == nil {
			return a
		}
		return p
	}
	for _, c := range binCandidates(os.Getenv("HOME")) {
		if isExec(c) {
			return c
		}
	}
	return ""
}

func binCandidates(home string) []string {
	var out []string
	if home != "" {
		out = append(out,
			filepath.Join(home, ".local", "bin", "mempalace"),                                        // pipx / uv tool default
			filepath.Join(home, ".local", "share", "uv", "tools", "mempalace", "bin", "mempalace"),   // uv tool venv
			filepath.Join(home, ".local", "share", "pipx", "venvs", "mempalace", "bin", "mempalace"), // pipx >= 1.3
			filepath.Join(home, ".local", "pipx", "venvs", "mempalace", "bin", "mempalace"),          // older pipx
		)
	}
	return append(out, "/opt/homebrew/bin/mempalace", "/usr/local/bin/mempalace")
}

func isExec(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// OpenPalace is the office's palace with the CLI found now ("" Bin when
// mempalace is not installed).
func OpenPalace(hiveRoot string) *Palace {
	model := strings.TrimSpace(os.Getenv("SB_MEMPALACE_MODEL"))
	if model != "embeddinggemma" {
		model = "minilm"
	}
	return &Palace{Bin: FindBin(), Path: PalacePath(hiveRoot), Model: model}
}

// Installed: the CLI is there.
func (p *Palace) Installed() bool { return p != nil && p.Bin != "" }

// ModelReady: the embedding model is on disk (mempalace runs offline, so
// without it every search and mine fails).
func (p *Palace) ModelReady() bool {
	rel := modelDirs[p.Model]
	var dir string
	if p.Model == "embeddinggemma" && (os.Getenv("HF_HUB_CACHE") != "" || os.Getenv("HF_HOME") != "") {
		base := os.Getenv("HF_HUB_CACHE")
		if base == "" {
			base = filepath.Join(os.Getenv("HF_HOME"), "hub")
		}
		dir = filepath.Join(append([]string{base}, rel[3:]...)...)
	} else {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(append([]string{home}, rel...)...)
	}
	ents, err := os.ReadDir(dir)
	return err == nil && len(ents) > 0
}

// Semantic: search and mine can run.
func (p *Palace) Semantic() bool { return p.Installed() && p.ModelReady() }

// device pins CPU on macOS: CoreML turns embeddinggemma's vectors into NaN
// (memory.ts, mempalaceDevice). A user's own choice wins.
func device(goos, override string) string {
	if override != "" || goos != "darwin" {
		return ""
	}
	return "cpu"
}

// env is the child environment: the palace, the model, offline.
func (p *Palace) env(offline bool) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "MEMPALACE_PALACE_PATH", "MEMPALACE_EMBEDDING_MODEL", "HF_HUB_OFFLINE", "TRANSFORMERS_OFFLINE":
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "MEMPALACE_PALACE_PATH="+p.Path, "MEMPALACE_EMBEDDING_MODEL="+p.Model)
	if d := device(runtime.GOOS, os.Getenv("MEMPALACE_EMBEDDING_DEVICE")); d != "" {
		out = append(out, "MEMPALACE_EMBEDDING_DEVICE="+d)
	}
	if offline {
		out = append(out, offlineEnv...)
	}
	return out
}

// run runs `mempalace args` with stdin closed (it can prompt).
func (p *Palace) run(ctx context.Context, offline bool, args ...string) (string, error) {
	if !p.Installed() {
		return "", errors.New("mempalace is not installed")
	}
	cmd := exec.CommandContext(ctx, p.Bin, args...)
	cmd.Env = p.env(offline)
	cmd.Stdin = nil
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	// SIGINT first: a mine then ends at a note it finished, and lets go of
	// its lock; killed after WaitDelay.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), fmt.Errorf("mempalace %s %w", args[0], errTimedOut)
	}
	if err != nil {
		msg := lastLines(errb.String(), 3)
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("mempalace %s: %s", args[0], msg)
	}
	return out.String(), nil
}

// lastLines: the last n meaningful stderr lines (no onnxruntime noise).
func lastLines(s string, n int) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "Warning:") || strings.Contains(strings.ToLower(l), "onnxruntime") {
			continue
		}
		keep = append(keep, l)
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, " ")
}

// SearchTimeout bounds one search (a cold model load takes seconds).
var SearchTimeout = 90 * time.Second

// Search asks the palace by meaning.
func (p *Palace) Search(query string, n int, wing string) ([]Hit, error) {
	if n <= 0 || n > 50 {
		n = 10
	}
	args := []string{"search", query, "--results", strconv.Itoa(n)}
	if wing != "" {
		args = append(args, "--wing", wing)
	}
	ctx, cancel := context.WithTimeout(context.Background(), SearchTimeout)
	defer cancel()
	out, err := p.run(ctx, true, args...)
	if err != nil {
		return nil, err
	}
	return ParseSearch(out), nil
}

// WakeUp is mempalace's digest for the start of a task (memory.ts wakeUp):
// free text, of the whole palace or of one wing.
func (p *Palace) WakeUp(wing string) (string, error) {
	args := []string{"wake-up"}
	if wing != "" {
		args = append(args, "--wing", wing)
	}
	ctx, cancel := context.WithTimeout(context.Background(), SearchTimeout)
	defer cancel()
	out, err := p.run(ctx, true, args...)
	return strings.TrimSpace(out), err
}

// MineTimeout bounds one mine.
var MineTimeout = 10 * time.Minute

// Mine files dir into the palace under wing (mempalace dedups, so mining
// again is safe).
func (p *Palace) Mine(dir, wing string) error {
	if err := p.writable(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), MineTimeout)
	defer cancel()
	_, err := p.run(ctx, true, "mine", dir, "--wing", wing, "--agent", wing)
	if err != nil && (p.Busy() || strings.Contains(err.Error(), "is held by") || strings.Contains(err.Error(), "already running")) {
		return ErrBusy
	}
	return err
}

// writable: MemPalace can end well with a palace it could not write, so sb
// looks first. A palace not made yet is writable when its folder is.
func (p *Palace) writable() error {
	const w, x = 2, 1 // W_OK, X_OK
	no := func(path string) error {
		return fmt.Errorf("the palace cannot be written: no permission on %s", path)
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return nil // MemPalace makes it, or says why not
	}
	if st.IsDir() && syscall.Access(p.Path, w|x) != nil {
		return no(p.Path)
	}
	ents, _ := os.ReadDir(p.Path)
	for _, e := range ents {
		f := filepath.Join(p.Path, e.Name())
		if (e.Type().IsRegular() || e.IsDir()) && errors.Is(syscall.Access(f, w), syscall.EACCES) {
			return no(f)
		}
	}
	return nil
}

var errTimedOut = errors.New("timed out")

// Busy reports whether another process writes the palace: MemPalace holds a
// flock beside it (.<name>.mempalace.lock) for as long as it does.
func (p *Palace) Busy() bool {
	f, err := os.OpenFile(filepath.Join(filepath.Dir(p.Path), "."+filepath.Base(p.Path)+".mempalace.lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	return errors.Is(err, syscall.EWOULDBLOCK)
}

// DownloadModel is the one time mempalace may go online: it mines one note
// into a throwaway palace, which makes it fetch the model, then deletes it.
func (p *Palace) DownloadModel() error {
	if !p.Installed() {
		return errors.New("mempalace is not installed")
	}
	work, err := os.MkdirTemp("", "sb-model-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if err := os.Mkdir(filepath.Join(work, "notes"), 0o755); err != nil {
		return err
	}
	note := "Scranton Branch downloads the memory model by filing this note. Pam reviewed the checkout page, Jim fixed the order history, and Michael merged both branches after the tests passed.\n"
	if err := os.WriteFile(filepath.Join(work, "notes", "note.md"), []byte(note), 0o644); err != nil {
		return err
	}
	tmp := &Palace{Bin: p.Bin, Path: filepath.Join(work, "palace"), Model: p.Model}
	ctx, cancel := context.WithTimeout(context.Background(), MineTimeout)
	defer cancel()
	if _, err := tmp.run(ctx, false, "mine", filepath.Join(work, "notes")); err != nil {
		return err
	}
	if !p.ModelReady() {
		return fmt.Errorf("mempalace finished but the %s model is not on disk (an older mempalace? `uv tool install mempalace@latest` or `pipx upgrade mempalace`)", p.Model)
	}
	return nil
}

var (
	hitSplit = regexp.MustCompile(`\n\s*\[\d+\]\s+`)
	sourceRe = regexp.MustCompile(`Source:\s*(.+)`)
	cosineRe = regexp.MustCompile(`cosine(?:_sim)?=([\d.]+)`)
	ruleRe   = regexp.MustCompile(`^\s*[-=─]{8,}\s*$`)
	metaRe   = regexp.MustCompile(`^\s*(Source:|Match:)`)
)

// ParseSearch reads `mempalace search` output (shared/memoryGraph.ts
// parsePalaceSearch): blocks "[n] wing / room", "Source: …",
// "Match: cosine=…", then the text.
func ParseSearch(out string) []Hit {
	blocks := hitSplit.Split("\n"+strings.ReplaceAll(out, "\r\n", "\n"), -1)
	var hits []Hit
	for _, b := range blocks[1:] {
		lines := strings.Split(b, "\n")
		wing, room, _ := strings.Cut(lines[0], "/")
		h := Hit{Wing: strings.TrimSpace(wing), Room: strings.TrimSpace(room)}
		if m := sourceRe.FindStringSubmatch(b); m != nil {
			h.Source = strings.TrimSpace(m[1])
		}
		if m := cosineRe.FindStringSubmatch(b); m != nil {
			h.Score, _ = strconv.ParseFloat(strings.TrimRight(m[1], "."), 64)
		}
		var body []string
		for _, l := range lines[1:] {
			if metaRe.MatchString(l) || ruleRe.MatchString(l) {
				continue
			}
			body = append(body, strings.TrimSpace(l))
		}
		h.Text = strings.TrimSpace(strings.Join(body, "\n"))
		if h.Text != "" {
			hits = append(hits, h)
		}
	}
	return hits
}
