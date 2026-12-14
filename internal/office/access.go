package office

// What one agent has: the connectors it may use and the office skills that
// reach it, changed from the agent's side (the connector and skill views
// change them from theirs).

import (
	"slices"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/skills"
)

// GrantTo sets what one agent may do with c. Taking it from one agent when
// everyone has it leaves the list of the others (members).
func (c *Connector) GrantTo(agent, level string, members []string) {
	if c.Level(agent) == level {
		return
	}
	if level == AccessNone {
		was := *c
		var left []string
		for _, a := range members {
			if a != agent && was.Allowed(a) {
				left = append(left, a)
			}
		}
		c.Agents, c.Access = left, nil
		for _, a := range left {
			c.SetLevel(a, was.Level(a))
		}
		if len(left) == 0 {
			c.Agents = []string{"-"}
		}
		return
	}
	if !c.Allowed(agent) {
		c.Agents = append(slices.DeleteFunc(slices.Clone(c.Agents), func(a string) bool { return a == "-" }), agent)
	}
	c.SetLevel(agent, level)
}

// SkillTo gives an office skill to one agent or takes it away.
func SkillTo(h *hive.Hive, dir, agent string, on bool, members []string) error {
	o, err := skills.Load(h)
	if err != nil {
		return err
	}
	e := o.Skills[dir]
	if e.Reaches(agent) == on {
		return nil
	}
	if on {
		_, err = skills.Enable(h, dir, []string{agent})
		return err
	}
	var left []string
	for _, a := range members {
		if a != agent && e.Reaches(a) {
			left = append(left, a)
		}
	}
	_, err = skills.SetAgents(h, dir, left)
	return err
}
