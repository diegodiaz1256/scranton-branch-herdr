package hive

// Offices, like the original app's: each office is its own hive (its own
// god, workers, mail and memory), named after a project. One herdr session
// keeps any number of them on disk:
//
//	<state>/scranton-branch-herdr/<session>/
//	  hive/                    the office "default" (the layout before offices)
//	  offices/<name>/hive/     every other office
//	  offices.json             workspace bindings and the active office
//
// Nothing starts by itself: an office runs only after the human opens it
// (Office: open, a hire, a message...) in this herdr server. herdr agent
// names are unique per server, so one office runs at a time; the others
// stay on disk until opened.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"
)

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
	// Active is the office the human opened in the herdr server Server
	// (the socket's identity); a restarted server has a new one, so a
	// restored pane never counts as opened.
	Active string `json:"active,omitempty"`
	Server string `json:"server,omitempty"`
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

// SetActive marks the office the human opened in this herdr server.
func SetActive(session, name, server string) error {
	return updateState(session, func(s *officesState) { s.Active, s.Server = name, server })
}

// ActiveOffice is the office opened in this herdr server, or "".
func ActiveOffice(session, server string) string {
	s := loadState(session)
	if s.Active == "" || server == "" || s.Server != server || !OfficeExists(session, s.Active) {
		return ""
	}
	return s.Active
}

// ClearActive forgets the active office if it is name.
func ClearActive(session, name string) error {
	return updateState(session, func(s *officesState) {
		if s.Active == name {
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
