package main

// The Office TUI's dialogs: a form (text fields, a select, a toggle), a
// confirm, a menu (the command palette and an agent's context menu, with
// a fuzzy filter) and a text reader. Each is a box over the view; a click
// outside it closes it, its buttons are clickable and show their key.

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type modalKind int

const (
	mForm modalKind = iota
	mConfirm
	mMenu
	mText
)

type fieldKind int

const (
	fText fieldKind = iota
	fSelect
	fToggle
)

// field is one form row.
type field struct {
	label string
	kind  fieldKind
	in    textinput.Model
	opts  []string
	opt   int
	on    bool
	hint  string
}

func (f field) value() string {
	switch f.kind {
	case fSelect:
		if f.opt < len(f.opts) {
			return f.opts[f.opt]
		}
		return ""
	case fToggle:
		if f.on {
			return "y"
		}
		return "n"
	}
	return f.in.Value()
}

func textField(label, val, placeholder string) field {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.CharLimit = 4000
	in.SetValue(val)
	return field{label: label, kind: fText, in: in}
}

func selectField(label string, opts []string, cur string) field {
	f := field{label: label, kind: fSelect, opts: opts}
	for i, o := range opts {
		if o == cur {
			f.opt = i
		}
	}
	if cur != "" && f.opts[f.opt] != cur {
		f.opts = append([]string{cur}, opts...)
		f.opt = 0
	}
	return f
}

func toggleField(label string, on bool, hint string) field {
	return field{label: label, kind: fToggle, on: on, hint: hint}
}

// menuItem is one palette or context menu entry.
type menuItem struct {
	title, key string
	run        func(m *tuiModel) tea.Cmd
}

// modal is the open dialog.
type modal struct {
	kind   modalKind
	title  string
	text   []string
	fields []field
	focus  int
	err    string
	// onOK runs with the field values (forms) or nil (confirm).
	onOK func(m *tuiModel, vals []string) tea.Cmd
	// menu
	items  []menuItem
	filter textinput.Model
	msel   int
	// text reader
	top int
}

func newForm(title string, fields []field, onOK func(m *tuiModel, vals []string) tea.Cmd) *modal {
	md := &modal{kind: mForm, title: title, fields: fields, onOK: onOK}
	md.focusField(0)
	return md
}

func newConfirm(title string, text string, onOK func(m *tuiModel) tea.Cmd) *modal {
	return &modal{kind: mConfirm, title: title, text: []string{text}, onOK: func(m *tuiModel, _ []string) tea.Cmd { return onOK(m) }}
}

func newMenu(title string, items []menuItem) *modal {
	in := textinput.New()
	in.Prompt = "› "
	in.Placeholder = "type to filter"
	in.Focus()
	return &modal{kind: mMenu, title: title, items: items, filter: in}
}

func newText(title string, lines []string) *modal {
	return &modal{kind: mText, title: title, text: lines}
}

func (md *modal) focusField(i int) {
	if len(md.fields) == 0 {
		return
	}
	md.focus = (i + len(md.fields)) % len(md.fields)
	for j := range md.fields {
		if j == md.focus && md.fields[j].kind == fText {
			md.fields[j].in.Focus()
		} else {
			md.fields[j].in.Blur()
		}
	}
}

func (md *modal) values() []string {
	var v []string
	for _, f := range md.fields {
		v = append(v, strings.TrimSpace(f.value()))
	}
	return v
}

// fuzzy: every rune of q appears in s, in order (case folded).
func fuzzy(s, q string) bool {
	s, q = strings.ToLower(s), strings.ToLower(strings.TrimSpace(q))
	i := 0
	for _, r := range s {
		if i < len(q) && rune(q[i]) == r {
			i++
		}
	}
	return i >= len(q)
}

// shown is the menu's filtered items.
func (md *modal) shown() []menuItem {
	var out []menuItem
	for _, it := range md.items {
		if fuzzy(it.title+" "+it.key, md.filter.Value()) {
			out = append(out, it)
		}
	}
	return out
}

// submit runs the dialog's action and closes it (a form that sets err
// stays open).
func (m *tuiModel) submitModal() tea.Cmd {
	md := m.modal
	switch md.kind {
	case mMenu:
		items := md.shown()
		if md.msel < len(items) {
			m.modal = nil
			return items[md.msel].run(m)
		}
		return nil
	case mText:
		m.modal = nil
		return nil
	}
	md.err = ""
	cmd := md.onOK(m, md.values())
	if md.err == "" && m.modal == md {
		m.modal = nil
	}
	return cmd
}

// modalKey handles a key while a dialog is open.
func (m *tuiModel) modalKey(msg tea.KeyMsg) tea.Cmd {
	md := m.modal
	k := msg.String()
	if k == "esc" || k == "ctrl+c" {
		m.modal = nil
		return nil
	}
	switch md.kind {
	case mConfirm:
		switch k {
		case "y", "Y", "enter":
			return m.submitModal()
		case "n", "N", "q":
			m.modal = nil
		}
		return nil
	case mText:
		switch k {
		case "up", "k":
			md.top = max(md.top-1, 0)
		case "down", "j":
			md.top++
		case "pgup":
			md.top = max(md.top-10, 0)
		case "pgdown", " ":
			md.top += 10
		case "q", "enter":
			m.modal = nil
		}
		return nil
	case mMenu:
		n := len(md.shown())
		switch k {
		case "up", "ctrl+p":
			md.msel = max(md.msel-1, 0)
			return nil
		case "down", "ctrl+n":
			md.msel = min(md.msel+1, max(n-1, 0))
			return nil
		case "enter":
			return m.submitModal()
		}
		var cmd tea.Cmd
		md.filter, cmd = md.filter.Update(msg)
		md.msel = min(md.msel, max(len(md.shown())-1, 0))
		return cmd
	}
	// A form.
	f := &md.fields[md.focus]
	switch k {
	case "tab", "down":
		md.focusField(md.focus + 1)
		return nil
	case "shift+tab", "up":
		md.focusField(md.focus - 1)
		return nil
	case "ctrl+s":
		return m.submitModal()
	case "enter":
		if md.focus == len(md.fields)-1 {
			return m.submitModal()
		}
		md.focusField(md.focus + 1)
		return nil
	}
	switch f.kind {
	case fSelect:
		switch k {
		case "left", "h":
			f.opt = (f.opt + len(f.opts) - 1) % len(f.opts)
		case "right", "l", " ":
			f.opt = (f.opt + 1) % len(f.opts)
		}
		return nil
	case fToggle:
		switch k {
		case " ", "left", "right", "y", "n":
			if k == "y" {
				f.on = true
			} else if k == "n" {
				f.on = false
			} else {
				f.on = !f.on
			}
		}
		return nil
	}
	var cmd tea.Cmd
	f.in, cmd = f.in.Update(msg)
	return cmd
}

// modalClick handles a click on a dialog zone.
func (m *tuiModel) modalClick(id string) tea.Cmd {
	md := m.modal
	switch {
	case id == "m:ok":
		return m.submitModal()
	case id == "m:cancel":
		m.modal = nil
	case strings.HasPrefix(id, "m:field:"):
		i := atoiSafe(strings.TrimPrefix(id, "m:field:"))
		if i < len(md.fields) {
			if md.focus == i {
				switch f := &md.fields[i]; f.kind {
				case fSelect:
					f.opt = (f.opt + 1) % len(f.opts)
				case fToggle:
					f.on = !f.on
				}
			}
			md.focusField(i)
		}
	case strings.HasPrefix(id, "m:item:"):
		md.msel = atoiSafe(strings.TrimPrefix(id, "m:item:"))
		return m.submitModal()
	}
	return nil
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// renderModal draws the dialog box centered in a w x h screen and
// registers its zones. It returns the box lines and its top-left corner.
func (m *tuiModel) renderModal(w, h int) ([]string, int, int) {
	md := m.modal
	bw := min(w-4, 76)
	if md.kind == mText {
		bw = min(w-4, 110)
	}
	cw := bw - 4
	var body []string
	type zl struct {
		line   int
		x0, x1 int
		id     string
	}
	var zs []zl
	btnRow := func(btns []string, ids []string) {
		line, x := "", 0
		for i, b := range btns {
			if i > 0 {
				line += " "
				x++
			}
			zs = append(zs, zl{len(body), x, x + vw(b), ids[i]})
			line += b
			x += vw(b)
		}
		body = append(body, line)
	}
	switch md.kind {
	case mConfirm:
		for _, t := range md.text {
			body = append(body, wrapText(t, cw, 0)...)
		}
		body = append(body, "")
		btnRow([]string{button("y", "Yes", true), button("n/Esc", "No", false)}, []string{"m:ok", "m:cancel"})
	case mForm:
		lw := 0
		for _, f := range md.fields {
			lw = max(lw, vw(f.label))
		}
		lw = min(lw, cw/3)
		for i, f := range md.fields {
			mark := "  "
			if i == md.focus {
				mark = stGold.Render("▸ ")
			}
			var val string
			switch f.kind {
			case fText:
				f.in.Width = max(cw-lw-6, 4)
				val = f.in.View()
			case fSelect:
				val = stGold.Render("◂ ") + stBold.Render(f.value()) + stGold.Render(" ▸")
			case fToggle:
				if f.on {
					val = stGold.Render("[x] yes")
				} else {
					val = stDim.Render("[ ] no")
				}
			}
			zs = append(zs, zl{len(body), 0, cw, "m:field:" + itoa(i)})
			body = append(body, mark+fit(stDim.Render(f.label), lw)+"  "+val)
			if f.hint != "" && i == md.focus {
				body = append(body, "  "+strings.Repeat(" ", lw)+"  "+stFaint.Render(clip(f.hint, cw-lw-4)))
			}
		}
		if md.err != "" {
			body = append(body, "")
			for _, l := range wrapText(md.err, cw, 3) {
				body = append(body, lipgloss.NewStyle().Foreground(colBlocked).Render(l))
			}
		}
		body = append(body, "")
		btnRow([]string{button("⏎", "OK", true), button("Esc", "Cancel", false)}, []string{"m:ok", "m:cancel"})
		body = append(body, stFaint.Render(clip("Tab/↑↓ move · ←→/Space change a choice · Ctrl+S submits", cw)))
	case mMenu:
		body = append(body, md.filter.View())
		items := md.shown()
		room := max(min(h-8, 16), 3)
		top := manageTop(md.msel, len(items), room)
		for i := top; i < min(top+room, len(items)); i++ {
			it := items[i]
			kh := stGold.Render(fit(it.key, 8))
			line := kh + " " + it.title
			if i == md.msel {
				line = stSel.Render(fit("▶ "+ansiStrip(kh)+" "+it.title, cw))
			} else {
				line = "  " + line
			}
			zs = append(zs, zl{len(body), 0, cw, "m:item:" + itoa(i)})
			body = append(body, line)
		}
		if len(items) == 0 {
			body = append(body, stDim.Render("  (no action matches)"))
		}
		body = append(body, "", stFaint.Render(clip("↑↓ select · Enter runs · Esc closes · click runs", cw)))
	case mText:
		room := max(h-6, 3)
		var lines []string
		for _, t := range md.text {
			lines = append(lines, wrapText(t, cw, 0)...)
		}
		md.top = clampInt(md.top, 0, max(len(lines)-room, 0))
		for i := md.top; i < min(md.top+room, len(lines)); i++ {
			body = append(body, lines[i])
		}
		foot := "↑↓ scroll · Esc/q closes"
		if len(lines) > room {
			foot = "lines " + itoa(md.top+1) + "–" + itoa(min(md.top+room, len(lines))) + " of " + itoa(len(lines)) + " · " + foot
		}
		body = append(body, "", stFaint.Render(clip(foot, cw)))
	}
	box := panel(md.title, bw, len(body)+2, body, true, 1)
	x0, y0 := max((w-bw)/2, 0), max((h-len(box))/2, 0)
	m.z.add(x0, y0, bw, len(box), "m:box")
	for _, z := range zs {
		m.z.add(x0+2+z.x0, y0+1+z.line, z.x1-z.x0, 1, z.id)
	}
	if md.kind == mText {
		m.z.add(x0, y0, bw, len(box), "scroll:modal")
	}
	return box, x0, y0
}

// button is a clickable label that shows its key: " h  Halt ".
func button(key, label string, primary bool) string {
	ks, ls := stBtnKey, stBtn
	if primary {
		ls = stBtnRed
	}
	if noColor() {
		return "[" + key + " " + label + "]"
	}
	return ks.Render(" "+key) + ls.Render(" "+label+" ")
}
