package hive

import (
	"net/url"
	"path/filepath"
	"strings"
)

// LinkHost is the host of deliverable links. herdr makes plain http(s)
// URLs Ctrl+clickable in any pane, and sb's link handler
// (herdr-plugin.toml) routes this host to the office's Deliverables view
// instead of the browser. .localhost never leaves the machine (RFC 6761).
const LinkHost = "sb.localhost"

// DeliverableURL is the link an agent prints for a file of this office:
// http://sb.localhost/<office>/<path from the hive root>, each segment
// escaped: terminals make http links clickable, not sb:// ones (those are
// understood too, and `sb links install` lets Windows open them). rel is
// slash or OS separated.
func (h *Hive) DeliverableURL(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "http://" + LinkHost + "/" + h.Name() + "/" + strings.TrimLeft(strings.Join(parts, "/"), "/")
}
