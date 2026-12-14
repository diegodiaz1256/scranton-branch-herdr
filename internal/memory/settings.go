package memory

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"scranton-branch-herdr/internal/hive"
)

// CondenseSettings are an office's effective settings for condensing:
// office.json over the defaults, with bad values ignored.
type CondenseSettings struct {
	On                            bool
	Model                         string
	OverKB, Sections, Keep, Every int
}

// CondenseKeys are the settings `sb memory condense --set` takes.
var CondenseKeys = []string{"model", "over-kb", "sections", "keep", "every"}

const condenseGap = 10 // sections between what is kept and what triggers

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99}$`)

func settingsOf(o hive.Office) CondenseSettings {
	s := CondenseSettings{On: o.MemoryCondense == nil || *o.MemoryCondense,
		Model: condenseModel, OverKB: condenseBytes >> 10, Sections: condenseSections, Keep: condenseKeep, Every: int(CondenseInterval / time.Minute)}
	c := o.Condense
	if c == nil {
		return s
	}
	t := s
	for _, v := range []struct {
		from int
		to   *int
	}{{c.OverKB, &t.OverKB}, {c.Sections, &t.Sections}, {c.Keep, &t.Keep}, {c.Every, &t.Every}} {
		if v.from != 0 {
			*v.to = v.from
		}
	}
	if c.Model != "" {
		t.Model = c.Model
	}
	if t.check() != nil {
		return s // a hand edit that makes no sense: the defaults
	}
	return t
}

// Settings are h's settings for condensing.
func Settings(h *hive.Hive) CondenseSettings { return settingsOf(h.Office()) }

func (s CondenseSettings) check() error {
	switch {
	case !modelRe.MatchString(s.Model):
		return fmt.Errorf("model: a claude model name or alias (haiku, sonnet, …)")
	case s.OverKB < 8 || s.OverKB > 4096:
		return fmt.Errorf("over-kb: 8 to 4096")
	case s.Keep < 1 || s.Keep > 200:
		return fmt.Errorf("keep: 1 to 200")
	case s.Sections < s.Keep+condenseGap || s.Sections > 10000:
		return fmt.Errorf("sections: %d (keep + %d) to 10000, or it would condense again and again", s.Keep+condenseGap, condenseGap)
	case s.Every < 5 || s.Every > 7*24*60:
		return fmt.Errorf("every: 5 to 10080 minutes")
	}
	return nil
}

// minBytes: a smaller file is never condensed by itself.
func (s CondenseSettings) minBytes() int { return min(condenseMinBytes, s.OverKB<<10) }

// tooLong: a memory.md the router condenses by itself. A few sections must
// have piled up past the kept ones, so big kept sections do not cause a
// model call for each new one.
func (s CondenseSettings) tooLong(b []byte) bool {
	return len(b) >= s.minBytes() && (len(b) > s.OverKB<<10 || countSections(string(b)) > s.Sections) &&
		len(parseMemory(string(b)).recent) >= s.Keep+max(1, s.Keep/3)
}

// SetCondense changes settings (keys: CondenseKeys); all or none.
func SetCondense(h *hive.Hive, set map[string]string) error {
	var bad error
	err := h.UpdateOffice(func(o *hive.Office) {
		s := settingsOf(*o)
		for k, v := range set {
			v = strings.TrimSpace(v)
			if k == "model" {
				s.Model = v
				continue
			}
			to := map[string]*int{"over-kb": &s.OverKB, "sections": &s.Sections, "keep": &s.Keep, "every": &s.Every}[k]
			if to == nil {
				bad = fmt.Errorf("unknown setting %q; settings: %s", k, strings.Join(CondenseKeys, ", "))
				return
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				bad = fmt.Errorf("%s: want a whole number", k)
				return
			}
			*to = n
		}
		if bad = s.check(); bad == nil {
			o.Condense = &hive.Condense{Model: s.Model, OverKB: s.OverKB, Sections: s.Sections, Keep: s.Keep, Every: s.Every}
		}
	})
	if bad != nil {
		return bad
	}
	return err
}

// TurnCondense turns condensing on or off for the office.
func TurnCondense(h *hive.Hive, on bool) error {
	return h.UpdateOffice(func(o *hive.Office) { o.MemoryCondense = &on })
}

// ResetCondense goes back to the default settings; on or off stays.
func ResetCondense(h *hive.Hive) error {
	return h.UpdateOffice(func(o *hive.Office) { o.Condense = nil })
}

func (s CondenseSettings) String() string {
	return fmt.Sprintf("model=%s over-kb=%d sections=%d keep=%d every=%d", s.Model, s.OverKB, s.Sections, s.Keep, s.Every)
}
