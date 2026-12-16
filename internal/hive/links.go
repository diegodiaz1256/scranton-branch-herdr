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

// LinkScheme is the scheme of the deliverable links agents print:
// sb://<office>/<path>. A terminal that takes the Ctrl+click itself
// (Windows Terminal opens http links in the browser before herdr sees
// them) hands sb:// to the OS, where `sb links install` registered sb.
// http://sb.localhost/... links are still understood.
const LinkScheme = "sb"

// DeliverableURL is the link an agent prints for a file of this office:
// sb://<office>/<path from the hive root>, each segment escaped. rel is
// slash or OS separated.
func (h *Hive) DeliverableURL(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return LinkScheme + "://" + h.Name() + "/" + strings.TrimLeft(strings.Join(parts, "/"), "/")
}
