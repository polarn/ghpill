package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	pickerFuzzel = "fuzzel"
	pickerRofi   = "rofi"
)

// choosePicker names the program --open runs. rofi falls back to fuzzel when
// it is not installed, so a waybar config can ask for it on any machine.
func choosePicker(name string, lookPath func(string) (string, error)) (string, error) {
	switch name {
	case pickerFuzzel:
		return pickerFuzzel, nil
	case pickerRofi:
		if _, err := lookPath(pickerRofi); err != nil {
			log.Printf("rofi not found, using fuzzel: %s", err)
			return pickerFuzzel, nil
		}
		return pickerRofi, nil
	}
	return "", fmt.Errorf("want fuzzel or rofi, got %q", name)
}

// Catppuccin Macchiato.
var palette = struct {
	text, subtext, overlay1, overlay0, surface2, surface1, base string
	mauve, lavender, sky, blue, green, yellow, peach, red       string
}{
	text: "#cad3f5", subtext: "#a5adcb", overlay1: "#8087a2", overlay0: "#6e738d",
	surface2: "#5b6078", surface1: "#494d64", base: "#24273a",
	mauve: "#c6a0f6", lavender: "#b7bdf8", sky: "#91d7e3", blue: "#8aadf4",
	green: "#a6da95", yellow: "#eed49f", peach: "#f5a97f", red: "#ed8796",
}

// The title column takes the longest title in the menu, up to maxTitle
// characters, and the window is as wide as the widest tab's rows need.
const (
	maxTitle = 80
	minTitle = 24
)

type tabKind int

const (
	tabMine tabKind = iota + 1
	tabReviews
	tabBots
	tabRuns
	tabOps
	tabInbox
)

type rofiTab struct {
	name     string
	kind     tabKind // zero for All
	sections []int
	count    int
}

var tabNames = []struct {
	name string
	kind tabKind
}{
	{"Mine", tabMine}, {"Reviews", tabReviews}, {"Bots", tabBots},
	{"Runs", tabRuns}, {"Ops", tabOps}, {"Inbox", tabInbox},
}

// rofiTabs lists All and every tab with something in it.
func rofiTabs(secs []section) []rofiTab {
	all := rofiTab{name: "All"}
	var tabs []rofiTab
	for _, t := range tabNames {
		tab := rofiTab{name: t.name, kind: t.kind}
		for i, s := range secs {
			if s.kind == t.kind {
				tab.sections = append(tab.sections, i)
				tab.count += bulkCount(s)
			}
		}
		if tab.count > 0 {
			tabs = append(tabs, tab)
		}
		all.count += tab.count
	}
	for i := range secs {
		all.sections = append(all.sections, i)
	}
	return append([]rofiTab{all}, tabs...)
}

func findTab(tabs []rofiTab, name string) (rofiTab, bool) {
	i := slices.IndexFunc(tabs, func(t rofiTab) bool { return strings.EqualFold(t.name, name) })
	if i < 0 {
		return rofiTab{}, false
	}
	return tabs[i], true
}

type span struct{ text, colour string }

// rowCols is a picker row split into the rofi menu's columns.
type rowCols struct {
	glyphColour string
	repo        string // owner/name, which the folded group's note counts
	owner, ref  string
	title       string
	titleColour string
	suffix      []span
	teams       string
	reasons     []string
}

func (c rowCols) spans() []span {
	out := slices.Clone(c.suffix)
	if c.teams != "" {
		out = append(out, span{c.teams, palette.overlay1})
	}
	for _, r := range c.reasons {
		out = append(out, span{glyphNotif + " " + r, palette.peach})
	}
	return out
}

func splitOwner(repo string) (owner, name string) {
	if owner, name, ok := strings.Cut(repo, "/"); ok {
		return owner, name
	}
	return "", repo
}

// notifReasons recovers the reasons foldNotifications hung on a row.
func notifReasons(folded string) []string {
	var out []string
	for f := range strings.FieldsSeq(folded) {
		if f != glyphNotif {
			out = append(out, f)
		}
	}
	return out
}

func prCols(pr PR, glyph, reasons string) rowCols {
	c := rowCols{glyphColour: palette.overlay1, titleColour: palette.text}
	switch glyph {
	case "✓":
		c.glyphColour = palette.green
	case glyphDraft:
		c.glyphColour, c.titleColour = palette.overlay0, palette.subtext
	}
	c.repo = pr.Repository.NameWithOwner
	c.owner, c.ref = splitOwner(c.repo)
	if pr.Number > 0 {
		c.ref += fmt.Sprintf("#%d", pr.Number)
	}
	if pr.Base != "" {
		c.ref += " → " + pr.Base
	}
	c.title = pr.Title
	if q := pr.Queue; q != nil {
		switch {
		case q.InQueue:
			s := "queued"
			switch {
			case q.Position > 0 && q.Total > 0:
				s += fmt.Sprintf(" %d/%d", q.Position, q.Total)
			case q.Position > 0:
				s += fmt.Sprintf(" #%d", q.Position)
			}
			if q.State != "" && q.State != "QUEUED" {
				s += " · " + humanQueueState(q.State)
			}
			c.suffix = append(c.suffix, span{s, palette.green})
		case q.Rejected():
			s := "dequeued · " + humanReason(q.RejectedReason)
			if age := humanAge(parseGHTime(q.RejectedAt)); age != "" {
				s += " (" + age + ")"
			}
			c.suffix = append(c.suffix, span{s, palette.red})
		}
	}
	switch {
	case pr.Comments == 1:
		c.suffix = append(c.suffix, span{"1 comment", palette.overlay1})
	case pr.Comments > 1:
		c.suffix = append(c.suffix, span{fmt.Sprintf("%d comments", pr.Comments), palette.overlay1})
	}
	c.reasons = notifReasons(reasons)
	return c
}

func reviewCols(r ReviewRequest, head, middle, reasons string) rowCols {
	c := rowCols{glyphColour: palette.blue, titleColour: palette.text}
	if r.Dependabot() || r.Renovate() {
		c.glyphColour = palette.overlay1
	}
	c.repo = r.Repo
	c.owner, c.ref = splitOwner(strings.Trim(strings.TrimSpace(head), "[]"))
	c.title = strings.TrimSpace(middle)
	if r.Author != "" && !r.Dependabot() && !r.Renovate() {
		c.suffix = append(c.suffix, span{r.Author, palette.overlay1})
	}
	if len(r.Teams) > 0 {
		c.teams = "for " + strings.Join(r.Teams, ", ")
	}
	c.reasons = notifReasons(reasons)
	return c
}

// runCols names a run's ID only when another listed run has the same repo
// and title, which is when the ID is what tells them apart.
func runCols(r Run, all []Run) rowCols {
	c := rowCols{glyphColour: palette.blue, titleColour: palette.text, title: r.Title(), repo: r.Repo}
	c.owner, c.ref = splitOwner(r.Repo)
	switch {
	case r.NeedsMe:
		s := "needs approval"
		if r.Environment != "" {
			s += " (" + r.Environment + ")"
		}
		c.glyphColour, c.titleColour = palette.yellow, palette.yellow
		c.suffix = append(c.suffix, span{s, palette.yellow})
	case r.Failed:
		c.glyphColour = palette.red
		c.suffix = append(c.suffix, span{r.Conclusion, palette.red})
	default:
		s := strings.ReplaceAll(r.Status, "_", " ")
		if r.Status == "in_progress" || s == "" {
			s = "running"
		}
		c.suffix = append(c.suffix, span{s, palette.blue})
	}
	twins := 0
	for _, o := range all {
		if o.Repo == r.Repo && o.Title() == r.Title() {
			twins++
		}
	}
	if twins > 1 {
		c.suffix = append(c.suffix, span{fmt.Sprintf("#%d", r.ID), palette.overlay1})
	}
	return c
}

func applyCols(p PendingRoot) rowCols {
	c := rowCols{glyphColour: palette.yellow, titleColour: palette.text, title: p.Root, repo: p.Repo}
	c.owner, c.ref = splitOwner(p.Repo)
	c.suffix = []span{{"needs apply", palette.yellow}, {plural(p.Commits, "commit"), palette.overlay1}}
	return c
}

func applyAllCols(ps []PendingRoot) rowCols {
	c := rowCols{glyphColour: palette.yellow, titleColour: palette.text,
		title: fmt.Sprintf("all %d roots", len(ps)), repo: ps[0].Repo}
	c.owner, c.ref = splitOwner(ps[0].Repo)
	c.suffix = []span{{"dispatch every apply", palette.yellow}}
	return c
}

func releaseCols(p PendingRelease) rowCols {
	c := rowCols{glyphColour: palette.lavender, titleColour: palette.text,
		title: plural(p.Commits, "commit") + " since " + p.LastTag, repo: p.Repo}
	c.owner, c.ref = splitOwner(p.Repo)
	c.suffix = []span{{"release " + p.Next(), palette.overlay1}}
	return c
}

func notificationCols(n Notification) rowCols {
	c := rowCols{glyphColour: palette.peach, titleColour: palette.text, title: n.Subject.Title,
		repo: n.Repository.FullName}
	c.owner, c.ref = splitOwner(n.Repository.FullName)
	c.suffix = []span{{strings.ReplaceAll(n.Reason, "_", " "), palette.overlay1}}
	return c
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// rofiText makes text from GitHub safe for a row: no character that ends a
// row or starts rofi's row options, and no Pango markup.
func rofiText(s string) string {
	return pangoEscape(plainText(s))
}

func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func fg(colour, s string) string {
	if s == "" {
		return ""
	}
	return `<span foreground="` + colour + `">` + rofiText(s) + `</span>`
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

func pad(s string, n int) string {
	if k := len([]rune(s)); k < n {
		return s + strings.Repeat(" ", n-k)
	}
	return s
}

func joinSpans(ss []span) string {
	var parts []string
	for _, s := range ss {
		parts = append(parts, s.text)
	}
	return strings.Join(parts, " · ")
}

// rofiMenu is everything the menu draws, built the same way by the process
// that starts rofi and by every call rofi makes back into ghpill.
type rofiMenu struct {
	secs     []section
	tabs     []rofiTab
	hidden   int
	oneOwner bool
	cols     int // row width in characters, the same in every tab
}

func newRofiMenu(cache PRCache, hidden int) rofiMenu {
	m := rofiMenu{secs: pickerSections(cache, rowTextWidth), hidden: hidden}
	m.tabs = rofiTabs(m.secs)
	m.oneOwner = oneOwner(m.secs)
	m.cols = m.width()
	return m
}

// width is the row width every tab is drawn at: wide enough for the widest
// tab's columns with its longest title, and for the hint and the tab bar,
// since rofi fixes the window's width when it starts.
func (m rofiMenu) width() int {
	cols := len([]rune(plainText(m.hint(m.tabs[0]))))
	bar := 0
	for _, t := range m.tabs {
		bar += len([]rune(fmt.Sprintf("%s %d", t.name, t.count))) + 3
	}
	cols = max(cols, bar)
	for _, tab := range m.tabs {
		title, indent := 0, 0
		for _, si := range tab.sections {
			if tab.kind == 0 && m.secs[si].bulk {
				indent = 2
			}
			for _, it := range m.secs[si].items {
				title = max(title, len([]rune(it.cols.title)))
			}
		}
		title = min(max(title, minTitle), maxTitle)
		cols = max(cols, m.widths(tab).fixed(indent)+title)
	}
	return cols
}

func oneOwner(secs []section) bool {
	owners := map[string]bool{}
	for _, s := range secs {
		for _, it := range s.items {
			if it.cols.owner != "" {
				owners[it.cols.owner] = true
			}
		}
	}
	return len(owners) <= 1
}

func (c rowCols) fullRef(oneOwner bool) string {
	if oneOwner || c.owner == "" {
		return c.ref
	}
	return c.owner + "/" + c.ref
}

func (m rofiMenu) ref(c rowCols) string {
	return c.fullRef(m.oneOwner)
}

func (m rofiMenu) plain(it item) string {
	return plainText(strings.Join([]string{m.ref(it.cols), it.cols.title, joinSpans(it.cols.spans())}, " "))
}

// widths sizes the reference and suffix columns to the longest in the tab,
// folded rows included, so unfolding a group never moves a column.
type widths struct{ ref, suffix int }

func (m rofiMenu) widths(tab rofiTab) widths {
	w := widths{ref: 8}
	for _, si := range tab.sections {
		for _, it := range m.secs[si].items {
			w.ref = max(w.ref, len([]rune(m.ref(it.cols))))
			w.suffix = max(w.suffix, len([]rune(joinSpans(it.cols.spans()))))
		}
	}
	w.ref = min(w.ref, 32)
	w.suffix = min(w.suffix, 34)
	return w
}

// fixed is what a row spends on everything but its title: the indent, glyph,
// reference, suffix, age and the gaps between them.
func (w widths) fixed(indent int) int {
	n := indent + 2 + w.ref + 2 + 2 + ageWidth
	if w.suffix > 0 {
		n += w.suffix + 2
	}
	return n
}

const ageWidth = 4

func (m rofiMenu) row(it item, w widths, indent int) string {
	c := it.cols
	titleWidth := m.cols - w.fixed(indent)
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", indent))
	b.WriteString(fg(c.glyphColour, it.glyph) + " ")
	ref := clip(m.ref(c), w.ref)
	if !m.oneOwner && c.owner != "" && len([]rune(ref)) > len([]rune(c.owner))+1 {
		b.WriteString(fg(palette.overlay0, c.owner+"/") + fg(palette.subtext, strings.TrimPrefix(ref, c.owner+"/")))
	} else {
		b.WriteString(fg(palette.subtext, ref))
	}
	b.WriteString(strings.Repeat(" ", w.ref-len([]rune(ref))+2))
	title := clip(c.title, titleWidth)
	b.WriteString(fg(c.titleColour, title) + strings.Repeat(" ", titleWidth-len([]rune(title))+2))
	if w.suffix > 0 {
		used := 0
		for i, s := range c.spans() {
			if i > 0 {
				if used+4 > w.suffix {
					break
				}
				b.WriteString(fg(palette.surface2, " · "))
				used += 3
			}
			t := clip(s.text, w.suffix-used)
			b.WriteString(fg(s.colour, t))
			used += len([]rune(t))
			if used >= w.suffix {
				break
			}
		}
		b.WriteString(strings.Repeat(" ", max(w.suffix-used, 0)+2))
	}
	b.WriteString(fg(palette.overlay0, fmt.Sprintf("%*s", ageWidth, humanAge(it.when))))
	return b.String()
}

// groupNote says what a folded group holds.
func groupNote(s section) string {
	n := bulkCount(s)
	repos := map[string]bool{}
	var names []string
	for _, it := range s.items {
		if len(it.dispatch) > 1 {
			continue
		}
		_, r := splitOwner(it.cols.repo)
		if r != "" && !repos[r] {
			repos[r] = true
			names = append(names, r)
		}
	}
	in := fmt.Sprintf(" in %d repos", len(repos))
	if len(repos) == 1 {
		in = " in " + names[0]
	}
	switch s.kind {
	case tabBots:
		return plural(n, "PR") + in
	case tabReviews:
		return plural(n, "review request") + in
	case tabOps:
		if s.items[0].release != nil {
			return strings.Join(names, ", ")
		}
		return plural(n, "root") + in
	case tabInbox:
		return fmt.Sprintf("%d unread", n)
	}
	return strconv.Itoa(n)
}

type rofiRow struct {
	text    string
	meta    string
	info    string
	heading bool
}

func (m rofiMenu) heading(title, note, meta string) rofiRow {
	text := `<span foreground="` + palette.overlay1 + `" weight="bold">` + rofiText(title) + `</span>`
	if note != "" {
		text += "  " + fg(palette.overlay0, note)
	}
	return rofiRow{text: text, meta: meta, heading: true}
}

func (m rofiMenu) sectionMeta(s section) string {
	var parts []string
	for _, it := range s.items {
		parts = append(parts, m.plain(it))
	}
	return strings.Join(parts, " ")
}

// view lays out one tab. All shows the sections that are not bulk under a
// heading each, then one row per bulk section under More, folded unless
// listed in unfolded; the other tabs show their sections unfolded, with a
// heading when there is more than one. groupRows maps a section to its row.
func (m rofiMenu) view(tab rofiTab, unfolded map[int]bool) (rows []rofiRow, groupRows map[int]int) {
	w := m.widths(tab)
	groupRows = map[int]int{}
	itemRow := func(si, ii int, indent int) rofiRow {
		it := m.secs[si].items[ii]
		return rofiRow{text: m.row(it, w, indent), info: fmt.Sprintf("i:%d:%d", si, ii)}
	}
	note := func(s section) string {
		if s.bulk {
			return groupNote(s)
		}
		return strconv.Itoa(bulkCount(s))
	}

	if tab.kind != 0 {
		for _, si := range tab.sections {
			s := m.secs[si]
			if len(tab.sections) > 1 {
				rows = append(rows, m.heading(s.title, note(s), m.sectionMeta(s)))
			}
			for ii := range s.items {
				rows = append(rows, itemRow(si, ii, 0))
			}
		}
		return rows, groupRows
	}

	var bulk []int
	for _, si := range tab.sections {
		s := m.secs[si]
		if s.bulk {
			bulk = append(bulk, si)
			continue
		}
		rows = append(rows, m.heading(s.title, note(s), m.sectionMeta(s)))
		for ii := range s.items {
			rows = append(rows, itemRow(si, ii, 0))
		}
	}
	if len(bulk) == 0 {
		return rows, groupRows
	}
	var more []string
	for _, si := range bulk {
		more = append(more, m.secs[si].title, m.sectionMeta(m.secs[si]))
	}
	rows = append(rows, m.heading("More", "", strings.Join(more, " ")))
	for _, si := range bulk {
		s := m.secs[si]
		open := unfolded[si]
		marker, colour := "▸", palette.overlay1
		if open {
			marker, colour = "▾", palette.mauve
		}
		text := fg(colour, marker) + " " + fg(palette.text, pad(s.title, w.ref)) + "  " + fg(palette.overlay0, groupNote(s))
		groupRows[si] = len(rows)
		rows = append(rows, rofiRow{text: text, meta: m.sectionMeta(s), info: fmt.Sprintf("g:%d", si)})
		if open {
			for ii := range s.items {
				rows = append(rows, itemRow(si, ii, 2))
			}
		}
	}
	return rows, groupRows
}

// rofiState is what one call hands the next through ROFI_DATA: the groups
// unfolded in the All tab.
func parseRofiState(data string) map[int]bool {
	unfolded := map[int]bool{}
	for f := range strings.SplitSeq(data, ",") {
		if i, err := strconv.Atoi(f); err == nil {
			unfolded[i] = true
		}
	}
	return unfolded
}

func formatRofiState(unfolded map[int]bool) string {
	var ids []int
	for i, open := range unfolded {
		if open {
			ids = append(ids, i)
		}
	}
	slices.Sort(ids)
	var parts []string
	for _, i := range ids {
		parts = append(parts, strconv.Itoa(i))
	}
	return strings.Join(parts, ",")
}

// rofiTarget is what a row's info names: a group (section) or an item.
type rofiTarget struct {
	group   bool
	section int
	item    int
}

func (m rofiMenu) parseInfo(info string) (rofiTarget, bool) {
	kind, rest, _ := strings.Cut(info, ":")
	switch kind {
	case "g":
		si, err := strconv.Atoi(rest)
		if err != nil || si < 0 || si >= len(m.secs) || !m.secs[si].bulk {
			return rofiTarget{}, false
		}
		return rofiTarget{group: true, section: si}, true
	case "i":
		a, b, _ := strings.Cut(rest, ":")
		si, err1 := strconv.Atoi(a)
		ii, err2 := strconv.Atoi(b)
		if err1 != nil || err2 != nil || si < 0 || si >= len(m.secs) || ii < 0 || ii >= len(m.secs[si].items) {
			return rofiTarget{}, false
		}
		return rofiTarget{section: si, item: ii}, true
	}
	return rofiTarget{}, false
}

// rofiPick resolves what the script recorded back to the item it names.
func (m rofiMenu) rofiPick(info string) (item, bool) {
	t, ok := m.parseInfo(info)
	if !ok || t.group {
		return item{}, false
	}
	return m.secs[t.section].items[t.item], true
}

// ROFI_RETV values: an entry picked, and the first two custom keys, which
// rofiKeys binds to Right and Left.
const (
	retvSelect   = 1
	retvKeyRight = 10
	retvKeyLeft  = 11
)

// rofiReply is one call's answer: either a screen to draw or a pick, which
// closes the menu.
type rofiReply struct {
	rows      []rofiRow
	unfolded  map[int]bool
	selection int // -1 keeps rofi's own
	pick      string
}

// step answers one call from rofi for a tab.
func (m rofiMenu) step(tab rofiTab, retv int, info, data string) rofiReply {
	unfolded := parseRofiState(data)
	t, ok := m.parseInfo(info)
	sel := -1
	inAll := tab.kind == 0
	if ok {
		switch {
		case retv == retvSelect && !t.group:
			return rofiReply{pick: info}
		case inAll && t.group && retv == retvSelect:
			unfolded[t.section] = !unfolded[t.section]
		case inAll && t.group && retv == retvKeyRight:
			unfolded[t.section] = true
		case inAll && retv == retvKeyLeft && (t.group || m.secs[t.section].bulk):
			unfolded[t.section] = false
		default:
			ok = false
		}
	}
	rows, groups := m.view(tab, unfolded)
	if ok {
		sel = groups[t.section]
	}
	return rofiReply{rows: rows, unfolded: unfolded, selection: sel}
}

func (m rofiMenu) hint(tab rofiTab) string {
	hint := "Tab switches tabs"
	if tab.kind == 0 && slices.ContainsFunc(m.secs, func(s section) bool { return s.bulk }) {
		hint = "→ unfolds a group, ← folds it · typing also finds what is folded · " + hint
	}
	return hint
}

func (m rofiMenu) message(tab rofiTab) string {
	return fg(palette.overlay0, m.hint(tab))
}

func writeRofiReply(w io.Writer, m rofiMenu, tab rofiTab, r rofiReply) {
	if r.pick != "" {
		return
	}
	opt := func(k, v string) { fmt.Fprintf(w, "\x00%s\x1f%s\n", k, v) }
	opt("prompt", fmt.Sprintf("%s %d", tab.name, tab.count))
	opt("message", m.message(tab))
	opt("markup-rows", "true")
	opt("no-custom", "true")
	opt("use-hot-keys", "true")
	// rofi applies these two to the transition after this output, so they
	// are always on: folding keeps what was typed and where the cursor is.
	opt("keep-selection", "true")
	opt("keep-filter", "true")
	if r.selection >= 0 {
		opt("new-selection", strconv.Itoa(r.selection))
	}
	opt("data", formatRofiState(r.unfolded))
	for _, row := range r.rows {
		var extra []string
		if row.heading {
			extra = append(extra, "nonselectable", "true")
		}
		if row.info != "" {
			extra = append(extra, "info", row.info)
		}
		if row.meta != "" {
			extra = append(extra, "meta", plainText(row.meta))
		}
		line := row.text
		if len(extra) > 0 {
			line += "\x00" + strings.Join(extra, "\x1f")
		}
		fmt.Fprintln(w, line)
	}
}

// The rofi menu runs in a directory of its own: the snapshot the menu draws,
// and the pick its last call records for the process that started rofi.
const (
	rofiSnapshotFile = "snapshot.json"
	rofiPickFile     = "pick"
)

type rofiSnapshot struct {
	Cache  PRCache `json:"cache"`
	Hidden int     `json:"hidden"`
}

func readRofiSnapshot(dir string) (rofiMenu, error) {
	data, err := os.ReadFile(filepath.Join(dir, rofiSnapshotFile))
	if err != nil {
		return rofiMenu{}, err
	}
	var snap rofiSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return rofiMenu{}, err
	}
	return newRofiMenu(snap.Cache, snap.Hidden), nil
}

// rofiScript answers rofi's call for a tab, as rofi's script mode expects.
func rofiScript(dir, tabName string) {
	m, err := readRofiSnapshot(dir)
	if err != nil {
		log.Fatalf("rofi menu: %s", err)
	}
	tab, ok := findTab(m.tabs, tabName)
	if !ok {
		log.Fatalf("rofi menu: no tab %q", tabName)
	}
	retv, _ := strconv.Atoi(os.Getenv("ROFI_RETV"))
	r := m.step(tab, retv, os.Getenv("ROFI_INFO"), os.Getenv("ROFI_DATA"))
	if r.pick != "" {
		if err := os.WriteFile(filepath.Join(dir, rofiPickFile), []byte(r.pick), 0600); err != nil {
			log.Printf("rofi menu: %s", err)
		}
		return
	}
	writeRofiReply(os.Stdout, m, tab, r)
}

// shellQuote quotes an argument for the shell-like parsing rofi applies to a
// script mode's command.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func rofiTheme(prompt string, tabs bool, width string) string {
	p := palette
	children := "inputbar, message, listview"
	input := "prompt, entry"
	if tabs {
		children = "inputbar, mode-switcher, message, listview"
		input = "textbox-prompt, entry"
	}
	return strings.Join([]string{
		`* { font: "JetBrainsMono Nerd Font 12"; background-color: transparent; text-color: ` + p.text + `; }`,
		`window { width: ` + width + `; background-color: ` + p.base + `de; border: 2px; border-color: ` + p.mauve + `; border-radius: 10px; padding: 12px; }`,
		`mainbox { spacing: 8px; children: [ ` + children + ` ]; }`,
		`inputbar { spacing: 8px; padding: 2px 6px; children: [ ` + input + ` ]; }`,
		`prompt, textbox-prompt { text-color: ` + p.lavender + `; }`,
		`textbox-prompt { expand: false; str: "` + strings.NewReplacer(`\`, ``, `"`, ``).Replace(prompt) + `"; }`,
		`entry { text-color: ` + p.text + `; cursor-color: ` + p.mauve + `; placeholder: "type to filter"; placeholder-color: ` + p.overlay0 + `; }`,
		`mode-switcher { spacing: 10px; padding: 0px 6px; }`,
		`button { expand: false; padding: 1px 6px; border-radius: 4px; text-color: ` + p.overlay1 + `; }`,
		`button selected { background-color: ` + p.mauve + `; text-color: ` + p.base + `; }`,
		`message { padding: 2px 6px; border: 0px; }`,
		`textbox { text-color: ` + p.text + `; }`,
		`listview { lines: 30; fixed-height: false; scrollbar: false; spacing: 0px; }`,
		`element { padding: 2px 6px; border-radius: 6px; }`,
		`element normal.normal, element alternate.normal, element normal.active, element alternate.active, element normal.urgent, element alternate.urgent { background-color: transparent; text-color: ` + p.text + `; }`,
		`element selected.normal, element selected.active, element selected.urgent { background-color: ` + p.surface1 + `; text-color: ` + p.text + `; }`,
		`element-text { text-color: inherit; highlight: bold ` + p.sky + `; }`,
	}, "\n")
}

// rofiKeys moves Tab and Shift-Tab to switching tabs, and Right and Left to
// folding, which leaves Ctrl+f and Ctrl+b to move the cursor in the filter.
var rofiKeys = []string{
	"-kb-mode-next", "Tab", "-kb-mode-previous", "ISO_Left_Tab",
	"-kb-element-next", "", "-kb-element-prev", "",
	"-kb-move-char-forward", "Control+f", "-kb-move-char-back", "Control+b",
	"-kb-custom-1", "Right", "-kb-custom-2", "Left",
}

func rofiPrompt(hidden int) string {
	if hidden > 0 {
		return fmt.Sprintf("GitHub · %d hidden >", hidden)
	}
	return "GitHub >"
}

// rofiArgs starts the menu on All, one script mode per tab, each calling
// exe back with the working directory.
func rofiArgs(exe, dir string, m rofiMenu) ([]string, error) {
	var modes []string
	for _, t := range m.tabs {
		cmd := fmt.Sprintf("%s --rofi-tab=%s --rofi-dir=%s --", shellQuote(exe), t.name, shellQuote(dir))
		if strings.ContainsAny(cmd, ",#") {
			return nil, errors.New("the ghpill or runtime path holds a comma or #, which rofi's mode list cannot carry")
		}
		modes = append(modes, t.name+":"+cmd)
	}
	first := 0
	rows, _ := m.view(m.tabs[0], nil)
	for i, r := range rows {
		if !r.heading {
			first = i
			break
		}
	}
	args := []string{"-no-config", "-modes", strings.Join(modes, ","), "-show", m.tabs[0].name,
		"-selected-row", strconv.Itoa(first), "-theme-str", rofiTheme(rofiPrompt(m.hidden), true, windowWidth(m.cols))}
	return append(args, rofiKeys...), nil
}

// pickRofi shows the menu and returns the item picked in it. It draws a
// snapshot of the cache, so the daemon's next tick cannot move rows under the
// cursor, and the tabs' calls record the pick for this process to act on once
// rofi has closed, exactly as the fuzzel path acts on what fuzzel returned.
func pickRofi(scope string, cache PRCache, hidden int) (item, bool) {
	m := newRofiMenu(cache, hidden)
	if len(m.secs) == 0 {
		return item{}, false
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("rofi menu: %s", err)
		return item{}, false
	}
	dir, err := os.MkdirTemp(filepath.Dir(cacheFilePath(scope)), "ghpill-rofi-")
	if err != nil {
		log.Printf("rofi menu: %s", err)
		return item{}, false
	}
	defer os.RemoveAll(dir)
	data, err := json.Marshal(rofiSnapshot{Cache: cache, Hidden: hidden})
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, rofiSnapshotFile), data, 0600)
	}
	if err != nil {
		log.Printf("rofi menu: %s", err)
		return item{}, false
	}
	args, err := rofiArgs(exe, dir, m)
	if err != nil {
		log.Printf("rofi menu: %s", err)
		return item{}, false
	}
	cmd := exec.Command(pickerRofi, args...)
	cmd.Stderr = os.Stderr
	_ = cmd.Run() // rofi exits non-zero on Escape; the pick file is the answer
	pick, err := os.ReadFile(filepath.Join(dir, rofiPickFile))
	if err != nil {
		return item{}, false
	}
	return m.rofiPick(string(pick))
}

// windowWidth fits rows of cols characters: the window's padding and border,
// the row's padding and a little slack, and never more than 95% of the screen.
func windowWidth(cols int) string {
	return fmt.Sprintf("calc( ( %dch + 44px ) min 95%% )", cols)
}

func rofiReleaseCommand(p PendingRelease) *exec.Cmd {
	return exec.Command(pickerRofi, "-dmenu", "-no-config", "-i",
		"-p", fmt.Sprintf("Release %s >", p.Repo),
		"-mesg", fg(palette.overlay0, "pick a version, or type one"),
		"-theme-str", rofiTheme("", false, "1130px"))
}
