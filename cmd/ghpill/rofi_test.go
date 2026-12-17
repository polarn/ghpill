package main

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func rofiFixture() PRCache {
	at := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	pr := func(n int, title string, draft bool) PR {
		p := PR{Title: title, URL: fmt.Sprintf("https://github.com/acme-internal/infra/pull/%d", n),
			Number: n, CreatedAt: at, IsDraft: draft}
		p.Repository.NameWithOwner = "acme-internal/infra"
		return p
	}
	review := func(n int, repo, author, title string) ReviewRequest {
		return ReviewRequest{Title: title, URL: fmt.Sprintf("https://github.com/acme-internal/%s/pull/%d", repo, n),
			Number: n, Repo: "acme-internal/" + repo, Author: author, UpdatedAt: at}
	}
	var n Notification
	n.ID, n.Reason, n.UpdatedAt = "1", "mention", at
	n.Repository.FullName = "acme-internal/handbook"
	n.Subject.Title, n.Subject.Type = "Who owns the pager rota?", "Issue"
	n.Subject.URL = "https://api.github.com/repos/acme-internal/handbook/issues/12"
	return PRCache{
		All: []PR{pr(1, "OPS-101 Rotate the keys", false), pr(2, "OPS-102 Split the config", true)},
		Reviews: []ReviewRequest{
			review(3, "web", "octocat", "Fix the table"),
			review(4, "web", "dependabot", "bump vite from 6.3.5 to 6.4.1"),
			review(5, "api", "dependabot", "bump actions/checkout from 4 to 5"),
		},
		Runs: []Run{{ID: 7, Repo: "acme-internal/infra", DisplayTitle: "ci", Status: "completed",
			Conclusion: "failure", Failed: true, HTMLURL: "https://github.com/acme-internal/infra/actions/runs/7"}},
		Pending: []PendingRoot{
			{Root: "app/dev", Repo: "acme-internal/infra", Commits: 1},
			{Root: "app/prod", Repo: "acme-internal/infra", Commits: 2},
		},
		Notifications: []Notification{n},
	}
}

func sectionIndex(t *testing.T, m rofiMenu, title string) int {
	t.Helper()
	for i, s := range m.secs {
		if s.title == title {
			return i
		}
	}
	t.Fatalf("no section %q", title)
	return -1
}

func TestChoosePicker(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/rofi", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	cases := []struct {
		name string
		look func(string) (string, error)
		want string
	}{
		{"fuzzel", missing, pickerFuzzel},
		{"rofi", found, pickerRofi},
		{"rofi", missing, pickerFuzzel},
	}
	for _, c := range cases {
		if got, err := choosePicker(c.name, c.look); err != nil || got != c.want {
			t.Errorf("choosePicker(%q) = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := choosePicker("wofi", found); err == nil {
		t.Error("an unknown picker was accepted")
	}
}

func TestRofiTabs(t *testing.T) {
	m := newRofiMenu(rofiFixture(), 0)
	var got []string
	for _, tab := range m.tabs {
		got = append(got, fmt.Sprintf("%s %d", tab.name, tab.count))
	}
	// Reviews holds one request from a person; the apply-all row is not
	// counted; Runs and Inbox hold one each; nothing is left out but tabs
	// with nothing in them, and there are none here.
	want := "All 9,Mine 2,Reviews 1,Bots 2,Runs 1,Ops 2,Inbox 1"
	if strings.Join(got, ",") != want {
		t.Errorf("tabs = %s, want %s", strings.Join(got, ","), want)
	}

	m = newRofiMenu(PRCache{All: rofiFixture().All}, 0)
	if len(m.tabs) != 2 || m.tabs[1].name != "Mine" {
		t.Errorf("empty tabs were not left out: %+v", m.tabs)
	}

	cases := map[string][]string{
		"Mine":    {"Pull requests", "Drafts"},
		"Reviews": {"Review requested"},
		"Bots":    {"Dependabot"},
		"Runs":    {"Workflow runs"},
		"Ops":     {"Needs terraform apply"},
		"Inbox":   {"Notifications"},
	}
	m = newRofiMenu(rofiFixture(), 0)
	for name, titles := range cases {
		tab, ok := findTab(m.tabs, name)
		if !ok {
			t.Fatalf("no %s tab", name)
		}
		var have []string
		for _, si := range tab.sections {
			have = append(have, m.secs[si].title)
		}
		if strings.Join(have, ",") != strings.Join(titles, ",") {
			t.Errorf("%s holds %v, want %v", name, have, titles)
		}
		rows, groups := m.view(tab, nil)
		if len(groups) != 0 {
			t.Errorf("%s has group rows; only All folds", name)
		}
		var headings int
		for _, r := range rows {
			if r.heading {
				headings++
			}
		}
		if want := len(titles); (want > 1 && headings != want) || (want == 1 && headings != 0) {
			t.Errorf("%s has %d headings for %d sections", name, headings, want)
		}
	}
}

func TestRofiAllTab(t *testing.T) {
	m := newRofiMenu(rofiFixture(), 0)
	rows, groups := m.view(m.tabs[0], nil)
	var headings []string
	for _, r := range rows {
		if r.heading {
			headings = append(headings, plainHeading(r.text))
		}
	}
	want := []string{"Pull requests", "Drafts", "Review requested", "Workflow runs", "More"}
	if strings.Join(headings, ",") != strings.Join(want, ",") {
		t.Errorf("headings = %v, want %v", headings, want)
	}
	if len(groups) != 3 {
		t.Errorf("got %d folded groups, want Dependabot, apply and notifications", len(groups))
	}
	for si, ri := range groups {
		if rows[ri].info != fmt.Sprintf("g:%d", si) {
			t.Errorf("group row %d names %q", ri, rows[ri].info)
		}
		if ri+1 < len(rows) && strings.HasPrefix(rows[ri+1].info, fmt.Sprintf("i:%d:", si)) {
			t.Errorf("group %q is open by default", m.secs[si].title)
		}
	}
}

func TestGroupNote(t *testing.T) {
	var reqs []ReviewRequest
	for n := 1; n <= 3; n++ {
		reqs = append(reqs, ReviewRequest{Title: fmt.Sprintf("change %d", n), Number: n, Repo: "acme-internal/web",
			URL: fmt.Sprintf("https://github.com/acme-internal/web/pull/%d", n), Author: "octocat"})
	}
	m := newRofiMenu(PRCache{Reviews: reqs, Releases: []PendingRelease{
		{Repo: "acme-internal/api", LastTag: "v1.0.0", Commits: 1, Bump: "patch"},
		{Repo: "acme-internal/web", LastTag: "v2.0.0", Commits: 2, Bump: "minor"},
	}}, 0)
	want := map[string]string{
		"web · 3":    "3 review requests in web",
		"Unreleased": "api, web",
	}
	for title, note := range want {
		if got := groupNote(m.secs[sectionIndex(t, m, title)]); got != note {
			t.Errorf("note for %q = %q, want %q", title, got, note)
		}
	}
}

func plainHeading(markup string) string {
	s := markup[strings.Index(markup, ">")+1:]
	return s[:strings.Index(s, "<")]
}

func TestRofiFolding(t *testing.T) {
	m := newRofiMenu(rofiFixture(), 0)
	all := m.tabs[0]
	deps := sectionIndex(t, m, "Dependabot")
	group := fmt.Sprintf("g:%d", deps)

	r := m.step(all, retvKeyRight, group, "")
	if !r.unfolded[deps] {
		t.Fatal("Right on a folded group did not unfold it")
	}
	if got := r.rows[r.selection].info; got != group {
		t.Errorf("after unfolding the cursor is on %q, want the group row", got)
	}
	for i, it := range m.secs[deps].items {
		row := r.rows[r.selection+1+i]
		if row.info != fmt.Sprintf("i:%d:%d", deps, i) {
			t.Errorf("row %d under the group is %q", i, row.info)
		}
		if !strings.HasPrefix(row.text, "  ") {
			t.Errorf("row %q under the group is not indented", it.cols.title)
		}
	}
	data := formatRofiState(r.unfolded)

	child := fmt.Sprintf("i:%d:1", deps)
	r = m.step(all, retvKeyLeft, child, data)
	if r.unfolded[deps] {
		t.Fatal("Left on a row in an open group did not fold it")
	}
	if got := r.rows[r.selection].info; got != group {
		t.Errorf("after folding the cursor is on %q, want the group row", got)
	}

	r = m.step(all, retvSelect, group, "")
	if !r.unfolded[deps] || r.pick != "" {
		t.Error("Enter on a folded group did not unfold it")
	}
	r = m.step(all, retvSelect, group, formatRofiState(r.unfolded))
	if r.unfolded[deps] {
		t.Error("Enter on an open group did not fold it")
	}

	r = m.step(all, retvKeyLeft, "i:0:0", data)
	if !r.unfolded[deps] || r.selection != -1 {
		t.Error("Left on a row outside any group changed the folds or moved the cursor")
	}
	r = m.step(all, retvKeyRight, "i:0:0", "")
	if len(formatRofiState(r.unfolded)) != 0 || r.selection != -1 {
		t.Error("Right on a plain row unfolded something or moved the cursor")
	}
}

func TestRofiFoldedSearch(t *testing.T) {
	m := newRofiMenu(rofiFixture(), 0)
	rows, groups := m.view(m.tabs[0], nil)
	g := rows[groups[sectionIndex(t, m, "Dependabot")]]
	for _, want := range []string{"bump vite from 6.3.5 to 6.4.1", "web#4", "api#5"} {
		if !strings.Contains(g.meta, want) {
			t.Errorf("folded Dependabot row cannot be found by %q: meta %q", want, g.meta)
		}
	}
	more := rows[groups[sectionIndex(t, m, "Dependabot")]-1]
	if !more.heading || !strings.Contains(more.meta, "bump vite") {
		t.Errorf("the More heading does not stay with a match inside it: %+v", more)
	}
}

func TestRofiPick(t *testing.T) {
	cache := rofiFixture()
	m := newRofiMenu(cache, 0)
	all := m.tabs[0]
	rows, _ := m.view(all, map[int]bool{sectionIndex(t, m, "Needs terraform apply"): true})

	byInfo := map[string]rofiRow{}
	for _, r := range rows {
		if r.heading && r.info != "" {
			t.Errorf("heading %q can be picked", r.text)
		}
		byInfo[r.info] = r
	}

	cases := []struct {
		section string
		item    int
		check   func(item) bool
	}{
		{"Pull requests", 0, func(it item) bool { return it.url == cache.All[0].URL }},
		{"Drafts", 0, func(it item) bool { return it.url == cache.All[1].URL }},
		{"Workflow runs", 0, func(it item) bool { return it.dismiss == 7 }},
		{"Needs terraform apply", 1, func(it item) bool { return len(it.dispatch) == 1 && it.dispatch[0].Root == "app/prod" }},
		{"Needs terraform apply", 2, func(it item) bool { return len(it.dispatch) == 2 }},
	}
	for _, c := range cases {
		info := fmt.Sprintf("i:%d:%d", sectionIndex(t, m, c.section), c.item)
		if _, ok := byInfo[info]; !ok {
			t.Errorf("no row for %s item %d", c.section, c.item)
		}
		r := m.step(all, retvSelect, info, "")
		if r.pick != info {
			t.Errorf("Enter on %s item %d recorded %q", c.section, c.item, r.pick)
		}
		it, ok := m.rofiPick(r.pick)
		if !ok || !c.check(it) {
			t.Errorf("%s item %d resolved to %+v", c.section, c.item, it)
		}
	}

	for _, info := range []string{"", "g:0", fmt.Sprintf("g:%d", sectionIndex(t, m, "Dependabot")), "i:99:0", "i:0:99", "i:-1:0", "i:0", "x:0:0", "i:a:b"} {
		if it, ok := m.rofiPick(info); ok {
			t.Errorf("rofiPick(%q) picked %+v", info, it)
		}
	}
	if r := m.step(all, retvSelect, "i:99:0", ""); r.pick != "" {
		t.Errorf("an unknown row was picked: %q", r.pick)
	}
}

func TestRofiEscaping(t *testing.T) {
	cache := rofiFixture()
	cache.All[0].Title = "Fix <b>bold</b> & \"quotes\"\nsecond line\x00\x1fmeta"
	cache.Reviews[0].Author = "<i>evil</i>"
	m := newRofiMenu(cache, 0)
	var out bytes.Buffer
	writeRofiReply(&out, m, m.tabs[0], m.step(m.tabs[0], 0, "", ""))

	text := out.String()
	var visible []string
	var lines int
	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(l, "\x00") {
			continue
		}
		lines++
		shown, options, _ := strings.Cut(l, "\x00")
		visible = append(visible, shown)
		if strings.Contains(options, "\x00") {
			t.Errorf("row %q holds more than one option separator", l)
		}
	}
	shown := strings.Join(visible, "\n")
	for _, bad := range []string{"<b>", "<i>evil"} {
		if strings.Contains(shown, bad) {
			t.Errorf("a row shows %q unescaped", bad)
		}
	}
	for _, good := range []string{"&lt;b&gt;bold&lt;/b&gt; &amp;", "&lt;i&gt;evil&lt;/i&gt;"} {
		if !strings.Contains(shown, good) {
			t.Errorf("no row shows %q", good)
		}
	}
	rows, _ := m.view(m.tabs[0], nil)
	if lines != len(rows) {
		t.Errorf("wrote %d rows for %d: a newline in a title split one", lines, len(rows))
	}
}

func TestRofiArgs(t *testing.T) {
	m := newRofiMenu(rofiFixture(), 2)
	args, err := rofiArgs("/opt/it's here/ghpill", "/run/user/1000/ghpill-rofi-1", m)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, "\n")
	if !strings.Contains(joined, `All:'/opt/it'\''s here/ghpill' --rofi-tab=All --rofi-dir='/run/user/1000/ghpill-rofi-1' --,Mine:`) {
		t.Errorf("modes are not quoted for rofi's parser:\n%s", joined)
	}
	if !strings.Contains(joined, "GitHub · 2 hidden >") {
		t.Error("the prompt does not say how many rows were hidden")
	}
	if _, err := rofiArgs("/opt/a,b/ghpill", "/run/user/1000/x", m); err == nil {
		t.Error("a comma in the path was let through into the mode list")
	}
}

// The fuzzel rows are what they were before the rofi columns existed: one
// label per row, no markup, the same prefix.
func TestFuzzelRowsCarryNoMarkup(t *testing.T) {
	cache := rofiFixture()
	cache.All[0].Title = "Fix <b>bold</b>"
	for _, it := range pickerItems(cache) {
		if strings.Contains(it.label, "<span") || strings.Contains(it.label, "&lt;") {
			t.Errorf("fuzzel row %q carries markup", it.label)
		}
	}
	if got := pickerItems(cache)[0].label; !strings.HasSuffix(got, "[acme-internal/infra#1] Fix <b>bold</b>") {
		t.Errorf("first fuzzel row = %q", got)
	}
}

var markupTag = regexp.MustCompile(`<[^>]*>`)

func visibleWidth(markup string) int {
	s := markupTag.ReplaceAllString(markup, "")
	s = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
	return len([]rune(s))
}

func TestRofiWidth(t *testing.T) {
	long := rofiFixture()
	long.All[0].Title = strings.Repeat("a", 100)
	long.All[1].Title = strings.Repeat("b", 78)
	m := newRofiMenu(long, 0)

	for _, tab := range m.tabs {
		unfolded := map[int]bool{}
		for _, si := range tab.sections {
			unfolded[si] = true
		}
		rows, groups := m.view(tab, unfolded)
		for i, r := range rows {
			if r.heading || slices.Contains(slices.Collect(maps.Values(groups)), i) {
				continue
			}
			if got := visibleWidth(r.text); got != m.cols {
				t.Errorf("%s row %d is %d wide, want %d: the age column would not line up", tab.name, i, got, m.cols)
			}
		}
	}

	all := m.tabs[0]
	w := m.widths(all)
	if title := m.cols - w.fixed(2); title != maxTitle {
		t.Errorf("an indented title on All gets %d characters, want the cap of %d", title, maxTitle)
	}
	rows, _ := m.view(all, nil)
	if !strings.Contains(rows[1].text, strings.Repeat("a", maxTitle-1)+"…") {
		t.Errorf("a 100-character title is not cut at %d: %q", maxTitle, visibleText(rows[1].text))
	}
	if !slices.ContainsFunc(rows, func(r rofiRow) bool { return strings.Contains(visibleText(r.text), strings.Repeat("b", 78)+" ") }) {
		t.Error("a 78-character title is cut")
	}

	short := newRofiMenu(PRCache{All: []PR{{Title: "Fix typo", URL: "u/1", Number: 1,
		Repository: Repository{NameWithOwner: "acme-internal/api"}}}}, 0)
	if short.cols >= m.cols || short.cols > 64 {
		t.Errorf("a menu of short titles is %d wide, the long one %d", short.cols, m.cols)
	}
	if got := windowWidth(150); got != "calc( ( 150ch + 44px ) min 95% )" {
		t.Errorf("windowWidth(150) = %q", got)
	}
}

func visibleText(markup string) string { return markupTag.ReplaceAllString(markup, "") }
