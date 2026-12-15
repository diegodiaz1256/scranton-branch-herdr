package cost

import (
	"os"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// IngestEvery: PostToolUse reads the transcript at most this often (Stop
// and the router always do). A variable for tests.
var IngestEvery = 10 * time.Second

// ingest reads what was appended to path since the last read, adds it to
// the ledger and refreshes the cached totals in s. A usage-limit stop found
// in the new records marks s limited. Called with the agent's lock held.
func ingest(h *hive.Hive, name, path string, s *State, now time.Time) error {
	if path == "" {
		path = s.Transcript
	}
	if path == "" {
		return nil
	}
	st, err := OpenStore(h.Root)
	if err != nil {
		return err
	}
	defer st.Close()
	t := TableFor(h.Root)
	src := sourceOf(h, name, path)
	cur := st.Cursor(path)
	var hits []*Hit
	for range 8 { // MaxRead each; a long history comes in a few reads
		data, off, ino, err := src.readTail(path, cur.Off, cur.Ino)
		if err != nil {
			return err
		}
		if off == cur.Off && ino == cur.Ino && len(data) == 0 {
			break
		}
		if off < cur.Off || (cur.Ino != 0 && ino != cur.Ino) {
			// A new file: no ids to dedupe against.
			cur.IDs, cur.File = nil, fileState{Skip: cur.File.Last}
		}
		recs := src.parse(data, &cur.File)
		for _, r := range recs {
			if r.ErrText == "" {
				continue
			}
			when := r.Time
			if when.IsZero() {
				when = now
			}
			hit := FindLimit(r.ErrText, when)
			if hit == nil {
				s.NoteError(when) // an API error that is not a limit: the storm arm
				continue
			}
			hit.Text = hive.Clean(hit.Text, 160)
			if hit.Reset.IsZero() {
				hit.Reset = when.Add(limitWait(h, hit.Kind))
			}
			hits = append(hits, hit)
		}
		cur.Off, cur.Ino = off, ino
		if _, _, err := st.Apply(name, path, cur, recs, t, now); err != nil {
			return err
		}
		cur = st.Cursor(path)
		if len(data) < MaxRead/2 {
			break
		}
	}
	day := Day(now)
	s.Today(day)
	u, usd := st.Agent(name, day)
	s.USD, s.Work, s.OfficeUSD = usd, u.Work(), st.Office(day)
	_, s.TotalUSD = st.Agent(name, "")
	s.Transcript, s.Off, s.LastIngest = path, cur.Off, now
	s.noteSample(now)
	// Only a limit that still holds counts (an old one in a resumed
	// session's history does not).
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i].Reset.After(now) {
			markLimited(h, name, s, hits[i], "transcript", now)
			break
		}
	}
	return nil
}

// limitWait is how long a limit without a reset time pauses the nudges.
func limitWait(h *hive.Hive, kind string) time.Duration {
	if n := h.Office().LimitWaitSecs; n > 0 {
		return time.Duration(n) * time.Second
	}
	if kind == KindUsage {
		return 15 * time.Minute
	}
	return 2 * time.Minute
}

// markLimited records a limit (a toast the first time it is seen).
func markLimited(h *hive.Hive, name string, s *State, hit *Hit, source string, now time.Time) {
	until := hit.Reset
	guessed := false
	if until.IsZero() {
		until, guessed = now.Add(limitWait(h, hit.Kind)), true
	}
	was := s.LimitedAt(now)
	s.Limited = &LimitState{Kind: hit.Kind, Until: until, Text: hive.Clean(hit.Text, 160), Source: source, Since: now, Guessed: guessed,
		Account: CurrentAccount(ProviderOf(h, name))}
	if was {
		return
	}
	h.Log(map[string]any{"kind": "limited", "agent": name, "limit": hit.Kind, "until": until.UTC().Format(time.RFC3339), "source": source})
	what := map[string]string{KindUsage: "hit its usage limit", KindRate: "is rate limited (429)", KindOverloaded: "got an overloaded API"}[hit.Kind]
	when := "resets " + until.Local().Format("15:04")
	if guessed {
		when = "no reset time given; checking again at " + until.Local().Format("15:04")
	}
	notify(name+" "+what, when+". Office nudges to it are paused until then.")
}

// Refresh reads new transcript lines for an agent (the router, on idle).
// Cheap when nothing was appended: one stat through ReadTail's checks.
func Refresh(h *hive.Hive, name string, now time.Time) State {
	s := LoadState(h, name)
	if s.Transcript == "" {
		return s
	}
	if st, err := os.Lstat(s.Transcript); err == nil && st.Size() == s.Off && s.Day == Day(now) {
		return s // nothing appended
	}
	return Update(h, name, func(s *State) {
		if s.Transcript != "" {
			_ = ingest(h, name, "", s, now)
		}
	})
}

// SetLimited marks an agent limited from outside the transcript (its pane).
func SetLimited(h *hive.Hive, name string, hit *Hit, source string, now time.Time) State {
	return Update(h, name, func(s *State) { markLimited(h, name, s, hit, source, now) })
}

// ClearLimited lifts a limit (the agent works again, or the notice left its
// screen after the reset time).
func ClearLimited(h *hive.Hive, name, why string) {
	cleared := false
	Update(h, name, func(s *State) {
		if s.Limited != nil {
			s.Limited, cleared = nil, true
		}
	})
	if cleared {
		h.Log(map[string]any{"kind": "limit-lifted", "agent": name, "why": why})
	}
}
