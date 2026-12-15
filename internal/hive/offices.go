package hive

// Offices, like the original app's: each office is its own hive (its own
// god, workers, mail and memory), named after a project. One herdr session
// keeps any number of them on disk:
//
//	<state>/scranton-branch-herdr/<session>/
//	  hive/                    the office "default" (the layout before offices)
//	  offices/<name>/hive/     every other office
//	  offices.json             workspace bindings and the open offices
//
// Nothing starts by itself: an office runs only after the human opens it
// (Office: open, a hire, a message...) in this herdr server. Several
// offices may run side by side, each in its own workspace(s): herdr agent
// names are unique per server, so an agent of an office other than
// "default" runs under a herdr name with its office in front (HerdrName);
// the human and the agents still call it by its own name.

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// HerdrNameMax is herdr's limit on an agent name ([a-z][a-z0-9_-]{0,31}).
const HerdrNameMax = 32

// HerdrName is the herdr agent name of agent name in office: the name
// itself in the default office (as before offices ran side by side), else
// "<office>_<name>". One longer than herdr allows keeps its start and ends
// in a short hash of the whole, so it stays unique.
func HerdrName(office, name string) string {
	if office == "" || office == DefaultOffice || name == "" {
		return name
	}
	full := office + "_" + name
	if len(full) <= HerdrNameMax {
		return full
	}
	f := fnv.New32a()
	_, _ = f.Write([]byte(full))
	sum := strconv.FormatUint(uint64(f.Sum32()), 36)
	for len(sum) < 7 {
		sum = "0" + sum
	}
	return full[:HerdrNameMax-len(sum)-1] + "-" + sum
}

// AgentFromHerdr is the agent name a herdr name stands for in office, given
// the office's members (isMember asks about one; members lists them, for
// a name cut to herdr's length): its HerdrName, or (an agent started
// before offices ran side by side) its bare name. "" when it is none.
func AgentFromHerdr(office, herdrName string, isMember func(string) bool, members func() []string) string {
	if herdrName == "" {
		return ""
	}
	if office != "" && office != DefaultOffice {
		if rest, ok := strings.CutPrefix(herdrName, office+"_"); ok && HerdrName(office, rest) == herdrName && NameRe.MatchString(rest) && isMember(rest) {
			return rest
		}
		if len(herdrName) == HerdrNameMax && strings.HasPrefix(office+"_", herdrName[:min(len(office)+1, HerdrNameMax-8)]) {
			for _, n := range members() {
				if HerdrName(office, n) == herdrName {
					return n
				}
			}
		}
	}
	if NameRe.MatchString(herdrName) && isMember(herdrName) {
		return herdrName
	}
	return ""
}

// DefaultOffice is the name of the hive that predates offices.
const DefaultOffice = "default"

// ErrNoOffice: nothing says which office a command is for.
var ErrNoOffice = errors.New("no office is open here: open one with Office: open (sb office open <name>)")

// StateBase is <state>/scranton-branch-herdr, where state is SB_HOME,
// XDG_STATE_HOME or ~/.local/state.
func StateBase() string {
	if b := os.Getenv("SB_HOME"); b != "" {
		return b
	}
	st := os.Getenv("XDG_STATE_HOME")
	if st == "" {
		home, _ := os.UserHomeDir()
		st = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(st, "scranton-branch-herdr")
}

// SessionBase is the folder of one herdr session's offices.
func SessionBase(session string) string {
	if session == "" {
		session = "default"
	}
	return filepath.Join(StateBase(), session)
}

// OfficeRoot is the hive of the named office.
func OfficeRoot(session, name string) string {
	if name == DefaultOffice {
		return filepath.Join(SessionBase(session), "hive")
	}
	return filepath.Join(SessionBase(session), "offices", name, "hive")
}

// OfficeInfo is one office for the picker.
type OfficeInfo struct {
	Name     string
	Root     string
	Project  string
	Agents   int
	LastUsed time.Time
}

// ListOffices lists the session's offices, most recently used first.
func ListOffices(session string) []OfficeInfo {
	var names []string
	if st, err := os.Stat(OfficeRoot(session, DefaultOffice)); err == nil && st.IsDir() {
		names = append(names, DefaultOffice)
	}
	ents, _ := os.ReadDir(filepath.Join(SessionBase(session), "offices"))
	for _, e := range ents {
		if e.IsDir() && NameRe.MatchString(e.Name()) && e.Name() != DefaultOffice {
			if _, err := os.Stat(filepath.Join(SessionBase(session), "offices", e.Name(), "hive")); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	var out []OfficeInfo
	for _, n := range names {
		h := &Hive{Root: OfficeRoot(session, n)}
		o := h.Office()
		info := OfficeInfo{Name: n, Root: h.Root, Project: o.Project, Agents: len(h.Members())}
		if t, err := time.Parse(time.RFC3339, o.LastUsed); err == nil {
			info.LastUsed = t
		} else if st, err := os.Stat(filepath.Join(h.Root, "log.jsonl")); err == nil {
			info.LastUsed = st.ModTime()
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastUsed.After(out[j].LastUsed) })
	return out
}

// OfficeExists reports whether the named office has a hive.
func OfficeExists(session, name string) bool {
	st, err := os.Stat(OfficeRoot(session, name))
	return err == nil && st.IsDir()
}

// officesState is offices.json.
type officesState struct {
	// Bindings: herdr workspace id -> office.
	Bindings map[string]string `json:"bindings,omitempty"`
	// Open are the offices the human opened in the herdr server Server
	// (the socket's identity); a restarted server has a new one, so a
	// restored pane never counts as opened. Active is the last one opened:
	// the office of a command that says nothing else.
	Active string   `json:"active,omitempty"`
	Open   []string `json:"open,omitempty"`
	Server string   `json:"server,omitempty"`
}

// open is the open offices; a file from before offices ran side by side
// has only Active.
func (s officesState) open() []string {
	if len(s.Open) == 0 && s.Active != "" {
		return []string{s.Active}
	}
	return s.Open
}

func statePath(session string) string { return filepath.Join(SessionBase(session), "offices.json") }

func loadState(session string) officesState {
	var s officesState
	if b, err := os.ReadFile(statePath(session)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Bindings == nil {
		s.Bindings = map[string]string{}
	}
	return s
}

func saveState(session string, s officesState) error {
	if err := os.MkdirAll(SessionBase(session), 0o755); err != nil {
		return err
	}
	return WriteJSONAtomic(statePath(session), s)
}

// updateState changes offices.json under a lock: two popups and a starting
// agent write it at the same time, and a lost binding sends the next
// action to the wrong office.
func updateState(session string, fn func(*officesState)) error {
	if err := os.MkdirAll(SessionBase(session), 0o755); err != nil {
		return err
	}
	defer (&Hive{Root: SessionBase(session)}).lock("offices")()
	s := loadState(session)
	fn(&s)
	return saveState(session, s)
}

// OfficeForWorkspace is the office bound to a herdr workspace, or "".
func OfficeForWorkspace(session, ws string) string {
	if ws == "" {
		return ""
	}
	n := loadState(session).Bindings[ws]
	if n != "" && OfficeExists(session, n) {
		return n
	}
	return ""
}

// BindWorkspace binds a herdr workspace to an office (one office per
// workspace; an office may keep several workspaces).
func BindWorkspace(session, ws, name string) error {
	if ws == "" {
		return nil
	}
	return updateState(session, func(s *officesState) { s.Bindings[ws] = name })
}

// SetActive marks an office as opened by the human in this herdr server
// (the others it opened stay open) and makes it the active one.
func SetActive(session, name, server string) error {
	return updateState(session, func(s *officesState) {
		open := s.open()
		if s.Server != server {
			open = nil // offices opened in an earlier server are not open
		}
		if !slices.Contains(open, name) {
			open = append(slices.Clip(open), name)
		}
		s.Active, s.Open, s.Server = name, open, server
	})
}

// ActiveOffice is the office opened last in this herdr server (still
// open), or "".
func ActiveOffice(session, server string) string {
	s := loadState(session)
	if s.Active == "" || server == "" || s.Server != server || !OfficeExists(session, s.Active) {
		return ""
	}
	return s.Active
}

// OpenOffices are the offices open in this herdr server, in the order
// they were opened.
func OpenOffices(session, server string) []string {
	s := loadState(session)
	if server == "" || s.Server != server {
		return nil
	}
	var out []string
	for _, n := range s.open() {
		if OfficeExists(session, n) {
			out = append(out, n)
		}
	}
	return out
}

// IsOpen: was the office opened in this herdr server (and not closed)?
func IsOpen(session, name, server string) bool {
	return slices.Contains(OpenOffices(session, server), name)
}

// ClearActive marks the office closed; when it was the active one, the
// office opened before it becomes active.
func ClearActive(session, name string) error {
	return updateState(session, func(s *officesState) {
		open := slices.DeleteFunc(slices.Clone(s.open()), func(n string) bool { return n == name })
		s.Open = open
		if s.Active == name {
			s.Active = ""
			if len(open) > 0 {
				s.Active = open[len(open)-1]
			}
		}
		if len(open) == 0 {
			s.Active, s.Server = "", ""
		}
	})
}

// CreateOffice makes a new office's hive with its project folder.
func CreateOffice(session, name, project string) (*Hive, error) {
	if !NameRe.MatchString(name) {
		return nil, errors.New("office name must match [a-z][a-z0-9_-]{0,31}")
	}
	h, err := Open(OfficeRoot(session, name))
	if err != nil {
		return nil, err
	}
	o := h.Office()
	o.Name, o.Project = name, project
	return h, h.SetOffice(o)
}

// Name is the office this hive belongs to: offices/<name>/hive, else
// "default" (the hive before offices, or an SB_HIVE elsewhere).
func (h *Hive) Name() string {
	dir := filepath.Dir(filepath.Clean(h.Root))
	if filepath.Base(h.Root) == "hive" && filepath.Base(filepath.Dir(dir)) == "offices" && NameRe.MatchString(filepath.Base(dir)) {
		return filepath.Base(dir)
	}
	return DefaultOffice
}

// CheckNewOfficeName: may an office in session take this name? The rules
// of a new office: herdr's name rule, not "default" (the hive before
// offices), and no office (or leftover folder) by that name.
func CheckNewOfficeName(session, name string) error {
	if !NameRe.MatchString(name) {
		return errors.New("office name must match [a-z][a-z0-9_-]{0,31}")
	}
	if name == DefaultOffice {
		return errors.New(`"default" is the office from before offices: pick another name`)
	}
	if OfficeExists(session, name) {
		return errors.New("there is an office called " + name + " already")
	}
	if _, err := os.Lstat(filepath.Dir(OfficeRoot(session, name))); err == nil {
		return errors.New(filepath.Dir(OfficeRoot(session, name)) + " exists: pick another name, or move that folder away")
	}
	return nil
}

// RenameOfficeState moves what offices.json says about office from to
// office to: the workspaces bound to it, the open list and the active
// office. It returns the workspaces bound to it.
func RenameOfficeState(session, from, to string) ([]string, error) {
	var ws []string
	err := updateState(session, func(s *officesState) {
		for k, v := range s.Bindings {
			if v == from {
				s.Bindings[k] = to
				ws = append(ws, k)
			}
		}
		if s.Active == from {
			s.Active = to
		}
		for i, n := range s.Open {
			if n == from {
				s.Open[i] = to
			}
		}
	})
	sort.Strings(ws)
	return ws, err
}
