package office

import (
	"scranton-branch-herdr/internal/avatar"
	"scranton-branch-herdr/internal/hive"
)

// IconMode is the office's icon set (SB_ICONS, office.json "icons", nerd).
func IconMode(h *hive.Hive) avatar.Mode { return avatar.Resolve(h.Office().Icons) }

// AvatarOf is a member's avatar from its role.json (the human and the
// system get theirs; an unknown name gets a stable default).
func AvatarOf(h *hive.Hive, name string) avatar.Avatar {
	role, kind := "", ""
	if r, err := h.Role(name); err == nil {
		role, kind = r.Role, r.Kind
	}
	return avatar.For(name, role, kind, name == h.Office().Orchestrator, IconMode(h))
}
