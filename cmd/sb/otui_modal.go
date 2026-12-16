package main

// The Office TUI's dialogs: a form (text fields, a multi-line box, a
// select, a toggle), a confirm, a menu (the command palette and an agent's
// context menu, with a fuzzy filter), a text reader with its own buttons,
// and custom ones (the office picker). Each is a box over the view; a
// click outside it closes it, its buttons are clickable and show their
// key. A popup that asks one thing is the same dialog alone (m.solo).

import (
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type modalKind int

const (
	mForm modalKind = iota
	mConfirm
	mMenu
	mText
	mCustom
)

type fieldKind int

const (
	fText fieldKind = iota
	fSelect
	fToggle
	fArea
)

// field is one form row.
type field struct {
	label string
	kind  fieldKind
	in    textinput.Model
	area  textarea.Model
	opts  []string
	opt   int
	on    bool
	hint  string
	// A select: what the list shows for each opt (nil: the opt itself),
	// whether another value may be typed, and who hears of a change.
	labels   []string
	free     bool
	onChange func(md *modal)
	na       string // why the field does not apply now ("": it does)
}

// shows is the text of a select's option i.
func (f field) shows(i int) string {
	if i < len(f.labels) {
		return f.labels[i]
	}
	if i < len(f.opts) {
		return f.opts[i]
	}
	return ""
}

// pick selects v, adding it to the list when it is not there.
func (f *field) pick(v string) {
	for i, o := range f.opts {
		if o == v {
			f.opt = i
			return
		}
	}
	if f.labels != nil {
		f.labels = append([]string{v}, f.labels...)
	}
	f.opts, f.opt = append([]string{v}, f.opts...), 0
}

// named is the form's field with that label (nil: none).
func (md *modal) named(label string) *field {
	for i := range md.fields {
		if md.fields[i].label == label {
			return &md.fields[i]
		}
	}
	return nil
}

// val is the value of the field with that label.
func (md *modal) val(label string) string {
	if f := md.named(label); f != nil {
		return strings.TrimSpace(f.value())
	}
	return ""
}

// fail shows err on the form, at the field with that label.
func (md *modal) fail(label, err string) tea.Cmd {
	md.err = err
	for i := range md.fields {
		if md.fields[i].label == label {
			md.focusField(i)
		}
	}
	return nil
}

// openList opens a select's options as a list to filter and pick from.
// The form comes back with the choice.
func (m *tuiModel) openList(i int) {
	md := m.modal
	md.focusField(i)
	f := &md.fields[i]
	if f.na != "" {
		return
	}
	set := func(m *tuiModel, v string) {
		m.modal = md
		f.pick(v)
		if f.onChange != nil {
			f.onChange(md)
		}
	}
	var items []menuItem
	for j, o := range f.opts {
		mark := ""
		if j == f.opt {
			mark = "now"
		}
		items = append(items, menuItem{f.shows(j), mark, func(m *tuiModel) tea.Cmd { set(m, o); return nil }})
	}
	if f.free {
		items = append(items, menuItem{"Another: type its name…", "", func(m *tuiModel) tea.Cmd {
			m.modal = newForm(f.label, []field{textField("Name", "", "exactly as the engine takes it")}, func(m *tuiModel, v []string) tea.Cmd {
				if v[0] == "" {
					m.modal.err = "type a name"
					return nil
				}
				set(m, v[0])
				return nil
			})
			m.modal.back = func(m *tuiModel) { m.modal = md }
			return nil
		}})
	}
	m.modal = newMenu(f.label, items)
	m.modal.msel, m.modal.back = f.opt, func(m *tuiModel) { m.modal = md }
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
	case fArea:
		return f.area.Value()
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

// newArea is a multi-line text box: Enter is the caller's (send), Ctrl+J
// or Alt+Enter break the line, a paste keeps its lines.
func newArea(val, placeholder string) textarea.Model {
	a := textarea.New()
	a.Prompt = ""
	a.ShowLineNumbers = false
	a.Placeholder = placeholder
	a.CharLimit = 20000
	a.MaxHeight = 0
	st := func(c lipgloss.TerminalColor) textarea.Style {
		b := lipgloss.NewStyle().Background(c)
		return textarea.Style{Base: b, CursorLine: b.Foreground(colCream), Text: b.Foreground(colCream), Placeholder: b.Foreground(colInk300), EndOfBuffer: b, Prompt: b, LineNumber: b, CursorLineNumber: b}
	}
	a.FocusedStyle, a.BlurredStyle = st(colFieldOn), st(colField)
	a.SetValue(val)
	return a
}

func areaField(label, val, placeholder string) field {
	return field{label: label, kind: fArea, area: newArea(val, placeholder)}
}

// areaKey edits a box; false: the key is not an edit (Enter, Esc, Tab).
func areaKey(a *textarea.Model, msg tea.KeyMsg) (tea.Cmd, bool) {
	switch msg.String() {
	case "ctrl+j", "alt+enter":
		a.InsertString("\n")
		return nil, true
	case "enter":
		// A line that ends in a backslash goes on, as in a shell.
		if v := a.Value(); strings.HasSuffix(v, "\\") {
			a.SetValue(strings.TrimSuffix(v, "\\") + "\n")
			return nil, true
		}
		return nil, false
	case "esc", "tab", "shift+tab", "ctrl+s", "ctrl+c":
		return nil, false
	case "up":
		if a.Line() == 0 {
			return nil, false
		}
	case "down":
		if a.Line() >= a.LineCount()-1 {
			return nil, false
		}
	}
	var cmd tea.Cmd
	*a, cmd = a.Update(msg)
	return cmd, true
}

// areaView draws a box w wide and as tall as its text, lo to hi lines.
func areaView(a *textarea.Model, w, lo, hi int) []string {
	a.SetWidth(max(w, 4))
	n := 0
	for _, l := range strings.Split(a.Value(), "\n") {
		n += 1 + strWidth(l)/max(w, 4)
	}
	a.SetHeight(clampInt(n, lo, max(hi, lo)))
	bg := lipgloss.NewStyle().Background(colField)
	if a.Focused() {
		bg = lipgloss.NewStyle().Background(colFieldOn)
	}
	ls := strings.Split(a.View(), "\n")
	for i := range ls {
		ls[i] = fillBg(ls[i], w, bg)
	}
	return ls
}

// fillBg gives a text box's line its background to the end: the widgets
// leave the cells after a placeholder or a short line plain.
func fillBg(l string, w int, bg lipgloss.Style) string {
	n := vw(strings.TrimRight(ansi.Strip(l), " "))
	if i := strings.Index(l, "\x1b[7"); i >= 0 {
		n = max(n, vw(l[:i])+1) // the cursor, on a blank
	}
	return ansi.Truncate(l, n, "") + bg.Render(strings.Repeat(" ", max(w-n, 0)))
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

// modalBtn is a text dialog's own button.
type modalBtn struct {
	key, label string
	primary    bool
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
	// A menu in sections (the quick menu): each item's section and id
	// (nil: one plain list); onPick hears which id ran.
	secs, ids []string
	onPick    func(id string)
	// text reader: draw makes its lines for a width (nil: text, wrapped)
	top  int
	draw func(m *tuiModel, w int) []string
	btns []modalBtn
	// custom: its body (h lines of room), its keys and its clicks
	body  func(m *tuiModel, w, h int) ([]string, []bz)
	onKey func(m *tuiModel, k string) tea.Cmd
	onHit func(m *tuiModel, id string, double bool) tea.Cmd
	wide  int // the widest the box may be (0: the kind's default)
	ok    string
	back  func(m *tuiModel) // where Esc goes (nil: the view)
	tag   string            // which dialog this is, for late answers
	first string            // a form's values when it opened
	// A form whose text boxes take @-mentions of deliverables, and the
	// picker's state.
	mentions bool
	men      mentionState
}

// closeModal closes the dialog, back to the one it came from.
func (m *tuiModel) closeModal() {
	md := m.modal
	m.modal = nil
	if md != nil && md.back != nil {
		md.back(m)
	}
}

func newForm(title string, fields []field, onOK func(m *tuiModel, vals []string) tea.Cmd) *modal {
	md := &modal{kind: mForm, title: title, fields: fields, onOK: onOK}
	md.focusField(0)
	md.first = strings.Join(md.values(), "\x00")
	return md
}

// typed: the form holds something the human would have to write again.
func (md *modal) typed() bool {
	return md.kind == mForm && strings.Join(md.values(), "\x00") != md.first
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
		f := &md.fields[j]
		f.in.Blur()
		if f.kind == fArea {
			f.area.Blur()
		}
		if j != md.focus {
			continue
		}
		switch f.kind {
		case fText:
			f.in.Focus()
		case fArea:
			f.area.Focus()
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
	want := []rune(strings.ToLower(strings.TrimSpace(q)))
	i := 0
	for _, r := range strings.ToLower(s) {
		if i < len(want) && want[i] == r {
			i++
		}
	}
	return i >= len(want)
}

// shown is the menu's filtered items: those that hold the text as typed
// first, then the loose matches.
func (md *modal) shown() []menuItem {
	var out []menuItem
	for _, i := range md.shownIdx() {
		out = append(out, md.items[i])
	}
	return out
}

// shownIdx is shown as indexes into md.items. Those that hold every word
// typed (in the title, key, section or id) come first, then the loose
// matches (the letters in order).
func (md *modal) shownIdx() []int {
	var out, loose []int
	q := strings.ToLower(strings.TrimSpace(md.filter.Value()))
	for i, it := range md.items {
		hay := it.title + " " + it.key
		if i < len(md.secs) {
			hay += " " + md.secs[i]
		}
		if i < len(md.ids) {
			hay += " " + md.ids[i]
		}
		low, all := strings.ToLower(hay), true
		for _, w := range strings.Fields(q) {
			all = all && strings.Contains(low, w)
		}
		switch {
		case all:
			out = append(out, i)
		case fuzzy(hay, q):
			loose = append(loose, i)
		}
	}
	return append(out, loose...)
}

// submit runs the dialog's action and closes it (a form that sets err
// stays open).
func (m *tuiModel) submitModal() tea.Cmd {
	md := m.modal
	switch md.kind {
	case mMenu:
		idx := md.shownIdx()
		if md.msel < len(idx) {
			i := idx[md.msel]
			m.modal = nil
			if md.onPick != nil && i < len(md.ids) {
				md.onPick(md.ids[i])
			}
			return m.soloBusy(md.items[i].run(m))
		}
		return nil
	case mText, mCustom:
		m.closeModal()
		return nil
	}
	md.err = ""
	m.last = md
	cmd := md.onOK(m, md.values())
	if md.err == "" && m.modal == md {
		m.modal = nil
	}
	return m.soloBusy(cmd)
}

// modalKey handles a key while a dialog is open.
func (m *tuiModel) modalKey(msg tea.KeyMsg) tea.Cmd {
	md := m.modal
	k := msg.String()
	if k == "ctrl+c" {
		m.modal = nil
		return nil
	}
	if k == "esc" {
		if md.men.on { // the picker closes, the @ stays
			md.men.on = false
			return nil
		}
		m.closeModal()
		return nil
	}
	switch md.kind {
	case mCustom:
		return md.onKey(m, k)
	case mConfirm:
		switch k {
		case "y", "Y", "enter":
			return m.submitModal()
		case "n", "N", "q":
			m.closeModal()
		}
		return nil
	case mText:
		for _, b := range md.btns {
			if b.key == k {
				m.modal = nil
				return m.soloBusy(b.run(m))
			}
		}
		switch k {
		case "up", "k":
			md.top = max(md.top-1, 0)
		case "down", "j":
			md.top++
		case "pgup":
			md.top = max(md.top-10, 0)
		case "pgdown", " ":
			md.top += 10
		case "home", "g":
			md.top = 0
		case "end", "G":
			md.top = 1 << 20 // clamped on draw
		case "q", "enter":
			m.closeModal()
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
		case "pgup":
			md.msel = max(md.msel-10, 0)
			return nil
		case "pgdown":
			md.msel = min(md.msel+10, max(n-1, 0))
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
	if f.kind == fArea && md.mentions {
		if cmd, ok := m.mentionKey(md, f, msg); ok {
			return cmd
		}
	} else if f.kind == fArea {
		if cmd, ok := areaKey(&f.area, msg); ok {
			return cmd
		}
	}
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
		if f.kind == fSelect && f.na == "" {
			m.openList(md.focus)
			return nil
		}
		if md.focus == len(md.fields)-1 {
			return m.submitModal()
		}
		md.focusField(md.focus + 1)
		return nil
	}
	if f.na != "" {
		return nil
	}
	if f.kind == fSelect && f.onChange != nil {
		defer func(was int) {
			if f.opt != was {
				f.onChange(md)
			}
		}(f.opt)
	}
	switch f.kind {
	case fSelect:
		switch k {
		case " ":
			m.openList(md.focus)
		case "left", "h":
			f.opt = (f.opt + len(f.opts) - 1) % len(f.opts)
		case "right", "l":
			f.opt = (f.opt + 1) % len(f.opts)
		default: // a letter jumps to the next option that starts with it
			for i := 1; len(k) == 1 && i <= len(f.opts); i++ {
				if j := (f.opt + i) % len(f.opts); strings.HasPrefix(strings.ToLower(f.shows(j)), k) {
					f.opt = j
					break
				}
			}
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
func (m *tuiModel) modalClick(id string, double bool) tea.Cmd {
	md := m.modal
	switch {
	case id == "m:ok":
		return m.submitModal()
	case id == "m:cancel":
		m.closeModal()
	case md.kind == mCustom:
		return md.onHit(m, strings.TrimPrefix(id, "m:"), double)
	case strings.HasPrefix(id, "m:btn:"):
		if i := atoiSafe(strings.TrimPrefix(id, "m:btn:")); i < len(md.btns) {
			m.modal = nil
			return m.soloBusy(md.btns[i].run(m))
		}
	case strings.HasPrefix(id, "m:field:"):
		i := atoiSafe(strings.TrimPrefix(id, "m:field:"))
		if i < len(md.fields) {
			md.focusField(i)
			switch f := &md.fields[i]; {
			case f.na != "":
			case f.kind == fSelect:
				m.openList(i)
			case f.kind == fToggle:
				f.on = !f.on
			}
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

// renderModal draws the dialog box centered in a w x h screen (a popup's
// only dialog fills it) and registers its zones. It returns the box lines
// and its top-left corner.
func (m *tuiModel) renderModal(w, h int) ([]string, int, int) {
	md := m.modal
	bw := 78
	switch md.kind {
	case mText:
		bw = 110
	case mConfirm:
		bw = 66
	}
	if md.wide > 0 {
		bw = md.wide
	}
	margin := 4
	if m.solo {
		bw, margin = w, 0
	} else if w < 60 {
		margin = 0
	}
	bw = min(w-margin, bw)
	cw, room := bw-4, max(h-4, 3) // the body's width and most lines
	if m.solo {
		cw, room = w-2, max(h-2, 3)
	}
	var body []string
	var zs []bz
	btnRow := func(btns []btnSpec) {
		ls, z := flowButtons(btns, cw)
		for i := range z {
			z[i].line += len(body)
		}
		zs = append(zs, z...)
		body = append(body, ls...)
	}
	switch md.kind {
	case mCustom:
		body, zs = md.body(m, cw, room)
		for i := range zs {
			zs[i].id = "m:" + zs[i].id
		}
	case mConfirm:
		for _, t := range md.text {
			body = append(body, wrapText(t, cw, 0)...)
		}
		body = append(body, "")
		btnRow([]btnSpec{{"y", orDefaultStr(md.ok, "Yes"), "m:ok", true}, {"n", "No", "m:cancel", false}})
	case mForm:
		foot := 0
		var errs []string
		if md.err != "" {
			errs = wrapText(md.err, cw, 3)
			foot += len(errs) + 1
		}
		hint := "Enter or Tab next field · Ctrl+S " + strings.ToLower(orDefaultStr(md.ok, "OK")) + " · Esc cancels"
		if md.focus == len(md.fields)-1 {
			hint = "Enter " + strings.ToLower(orDefaultStr(md.ok, "OK")) + " · Esc cancels"
		}
		if f := md.fields[md.focus]; f.kind == fArea && md.focus < len(md.fields)-1 {
			hint = "Enter next field · Ctrl+J new line · Ctrl+S " + strings.ToLower(orDefaultStr(md.ok, "OK"))
		} else if f.kind == fArea {
			hint = "Enter " + strings.ToLower(orDefaultStr(md.ok, "OK")) + " · Ctrl+J new line · Esc cancels"
		} else if f.kind == fSelect || f.kind == fToggle {
			hint = map[bool]string{true: "Enter opens the list · ←→ changes it", false: "Space changes it"}[f.kind == fSelect] + " · Tab next · Ctrl+S " + strings.ToLower(orDefaultStr(md.ok, "OK"))
		}
		foot += 3 // blank, buttons, hint
		lw := 0
		for _, f := range md.fields {
			if f.kind != fArea {
				lw = max(lw, vw(f.label))
			}
		}
		lw = min(lw, max(cw/3, 14))
		var rows []string
		var rz []bz
		f0, f1 := 0, 0 // the focused field's rows
		for i := range md.fields {
			f := &md.fields[i]
			on := i == md.focus
			mark, lab := "  ", stDim.Render(clip(f.label, cw-4))
			if on {
				mark, lab = stGold.Render("▸ "), stGold.Render(clip(f.label, cw-4))
				f0 = len(rows)
			}
			id := "m:field:" + itoa(i)
			if f.kind == fArea {
				rows = append(rows, mark+lab)
				others := 0
				for _, g := range md.fields {
					if g.kind != fArea {
						others++
					}
				}
				space := room - foot - others - 1 - len(wrapText(f.hint, cw-2, 2))
				lo := 3
				if m.solo {
					lo = max(space, 3) // a popup's box uses what there is
				}
				for _, l := range areaView(&f.area, cw-2, lo, max(min(space, 12), lo)) {
					rz = append(rz, bz{len(rows), 0, cw, id})
					rows = append(rows, "  "+l)
				}
				if md.men.on && on {
					rows = append(rows, m.mentionRows(f.area.Value(), md.men.sel, cw)...)
				}
			} else {
				var val string
				switch f.kind {
				case fText:
					bg := lipgloss.NewStyle().Background(colField)
					if on {
						bg = lipgloss.NewStyle().Background(colFieldOn)
					}
					f.in.TextStyle, f.in.PlaceholderStyle = bg.Foreground(colCream), bg.Foreground(colInk300)
					f.in.Width = max(cw-lw-5, 4)
					val = fillBg(f.in.View(), cw-lw-4, bg)
				case fSelect:
					val = stBold.Render(clip(f.shows(f.opt), max(cw-lw-7, 4))) + stGold.Render(" ▾")
				case fToggle:
					if f.on {
						val = stGold.Render("[x] yes")
					} else {
						val = stDim.Render("[ ] no")
					}
				}
				if f.na != "" {
					val = stFaint.Render(clip(f.na, cw-lw-4))
				}
				rz = append(rz, bz{len(rows), 0, cw, id})
				rows = append(rows, mark+fit(lab, lw)+"  "+val)
			}
			if f.hint != "" && on {
				ind := lw + 4
				if f.kind == fArea {
					ind = 2
				}
				for _, l := range wrapText(f.hint, cw-ind, 2) {
					rows = append(rows, strings.Repeat(" ", ind)+stFaint.Render(l))
				}
			}
			if on {
				f1 = len(rows)
			}
		}
		// More fields than lines: a window that holds the focused one.
		top, n := 0, max(room-foot, 1)
		if len(rows) > n {
			top = clampInt(f0-(n-(f1-f0))/2, 0, len(rows)-n)
		}
		for i := top; i < min(top+n, len(rows)); i++ {
			body = append(body, rows[i])
		}
		for _, z := range rz {
			if z.line -= top; z.line >= 0 && z.line < n {
				zs = append(zs, z)
			}
		}
		if len(rows) > n {
			hint = "fields " + itoa(md.focus+1) + "/" + itoa(len(md.fields)) + " · " + hint
		}
		if len(errs) > 0 {
			body = append(body, "")
			for _, l := range errs {
				body = append(body, fg(colBlocked).Bold(true).Render(l))
			}
		}
		for m.solo && len(body) < room-3 {
			body = append(body, "")
		}
		body = append(body, "")
		btnRow([]btnSpec{{"⏎", orDefaultStr(md.ok, "OK"), "m:ok", true}, {"Esc", "Cancel", "m:cancel", false}})
		body = append(body, stFaint.Render(clip(hint, cw)))
	case mMenu:
		md.filter.Width = cw - 4
		body = append(body, md.filter.View(), stFaint.Render(strings.Repeat("─", cw)))
		items := md.shown()
		n := max(room-4, 3)
		if !m.solo {
			n = min(n, 18)
		}
		kw := 0
		for _, it := range md.items {
			kw = max(kw, vw(it.key))
		}
		// The rows: the items under their section's header while nothing
		// is typed; with a filter, each says its section.
		type mrow struct {
			head string
			i    int // the item (-1: a header)
		}
		var rows []mrow
		idx, sel, last := md.shownIdx(), 0, ""
		filtering := strings.TrimSpace(md.filter.Value()) != ""
		secOf := func(i int) string {
			if j := idx[i]; j < len(md.secs) {
				return md.secs[j]
			}
			return ""
		}
		for i := range items {
			if sec := secOf(i); !filtering && sec != "" && sec != last {
				rows = append(rows, mrow{head: sec, i: -1})
				last = sec
			}
			if i == md.msel {
				sel = len(rows)
			}
			rows = append(rows, mrow{i: i})
		}
		top := manageTop(sel, len(rows), n)
		if top > 0 && rows[top-1].i < 0 && sel-top < n-1 {
			top-- // a section's header stays with its first item
		}
		for r := top; r < min(top+n, len(rows)); r++ {
			if rows[r].i < 0 {
				body = append(body, stGold.Render(clip("─ "+rows[r].head+" ", cw)))
				continue
			}
			i := rows[r].i
			it := items[i]
			title := it.title
			if sec := secOf(i); filtering && sec != "" {
				title = fit(title, max(cw-kw-6-vw(sec)-3, 8)) + stFaint.Render(" · "+sec)
			}
			line := "  " + fit(title, cw-kw-4) + "  " + stGold.Render(fit(it.key, kw))
			if i == md.msel {
				line = selLine(line, cw)
			}
			zs = append(zs, bz{len(body), 0, cw, "m:item:" + itoa(i)})
			body = append(body, line)
		}
		if len(items) == 0 {
			body = append(body, stDim.Render("  Nothing matches. Backspace widens the search."))
		}
		for m.solo && len(body) < room-2 {
			body = append(body, "")
		}
		foot := "↑↓ select · Enter or a click runs · Esc closes"
		if len(items) > n {
			foot = itoa(md.msel+1) + "/" + itoa(len(items)) + " · " + foot
		}
		body = append(body, "", stFaint.Render(clip(foot, cw)))
	case mText:
		var lines []string
		if md.draw != nil {
			lines = md.draw(m, cw)
		} else {
			for _, t := range md.text {
				lines = append(lines, wrapText(t, cw, 0)...)
			}
		}
		btns := make([]btnSpec, 0, len(md.btns)+1)
		for i, b := range md.btns {
			btns = append(btns, btnSpec{b.key, b.label, "m:btn:" + itoa(i), b.primary})
		}
		btns = append(btns, btnSpec{"Esc", "Close", "m:cancel", false})
		bl, _ := flowButtons(btns, cw)
		n := max(room-2-len(bl), 2)
		md.top = clampInt(md.top, 0, max(len(lines)-n, 0))
		for i := md.top; i < min(md.top+n, len(lines)); i++ {
			body = append(body, lines[i])
		}
		for m.solo && len(body) < n {
			body = append(body, "")
		}
		rule := strings.Repeat("─", cw)
		if len(lines) > n {
			rule = ansi.Truncate("── lines "+itoa(md.top+1)+"–"+itoa(min(md.top+n, len(lines)))+" of "+itoa(len(lines))+" · ↑↓ PgUp PgDn scroll "+strings.Repeat("─", cw), cw, "")
		}
		body = append(body, stFaint.Render(rule))
		btnRow(btns)
	}
	var box []string
	ox, oy := 2, 1 // the body in the box
	if m.solo {    // herdr draws the popup's border
		ox, oy = 1, 2
		box = soloFrame(md.title, body, w, h)
	} else {
		box = panel(md.title, bw, len(body)+2, body, true, 1)
	}
	x0, y0 := max((w-bw)/2, 0), max((h-len(box))/2, 0)
	m.z.add(x0, y0, bw, len(box), "m:box")
	for _, z := range zs {
		if z.line < len(body) {
			m.z.add(x0+ox+z.x0, y0+oy+z.line, z.x1-z.x0, 1, z.id)
		}
	}
	m.z.add(x0, y0, bw, len(box), "scroll:modal")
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
