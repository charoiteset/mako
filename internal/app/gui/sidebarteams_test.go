package gui

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/inspect"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/wire/protocol"
)

// teamSessions are the sessions ant, bee, cat and dog, bee and dog spawned by
// ant.
func teamSessions() []*protocol.SessionInfo {
	all := slotSessions("ant", "bee", "cat", "dog")
	all[1].ParentSessionId, all[3].ParentSessionId = "ant000000", "ant000000"
	return all
}

func namesOf(ids []string) []string {
	var names []string
	for _, id := range ids {
		names = append(names, id[:3])
	}
	return names
}

// An agent's team is listed under it, in each group what of it the group has.
func TestATeamIsListedUnderItsLead(t *testing.T) {
	m := newShortcutsTestModel(t)
	sessions := teamSessions()
	sessions[0].Status, sessions[1].Status, sessions[2].Status = protocol.AgentWorking, protocol.AgentWorking, protocol.AgentWaiting
	signal.Set(m.sessions.Sessions, sessions)
	st := newSidebarState(m)
	list := func(v agentView) agentList {
		return signal.Untrack(func() agentList { return m.listAgents(st, 0, v) })
	}
	check := func(when string, l agentList, want ...string) {
		t.Helper()
		if got := namesOf(l.rows()); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
	}
	check("by name", list(agentView{Group: agentGroupNone, Sort: agentSortName}), "ant", "bee", "dog", "cat")
	check("waiting first", list(agentView{Group: agentGroupNone, Sort: agentSortStatus}), "cat", "ant", "bee", "dog")
	check("by status", list(agentView{Group: agentGroupStatus, Sort: agentSortName}), "cat", "ant", "bee", "dog")
	check("working", list(agentView{Group: agentGroupNone, Sort: agentSortName, Filter: "working"}), "ant", "bee")

	m.foldTeam("ant000000", true)
	l := list(agentView{Group: agentGroupNone, Sort: agentSortName})
	check("folded", l, "ant", "cat")
	if l.shown() != 4 || l.counts[""] != 4 || l.counts["working"] != 2 {
		t.Errorf("folded, the list counts %d, and %v", l.shown(), l.counts)
	}
	// A status picked shows every agent of it.
	check("working, folded", list(agentView{Group: agentGroupNone, Sort: agentSortName, Filter: "working"}), "ant", "bee")
	m.foldTeam("ant000000", false)

	// One that waits brings its team up, where those come first.
	sessions = teamSessions()
	sessions[2].Status, sessions[3].Status = protocol.AgentWorking, protocol.AgentWaiting
	signal.Set(m.sessions.Sessions, sessions)
	check("one of the team waits", list(agentView{Group: agentGroupNone, Sort: agentSortStatus}), "ant", "dog", "bee", "cat")

	// A pinned lead takes its team along, and one pinned alone leaves it.
	m.togglePin("dog000000")
	check("dog pinned", list(agentView{Group: agentGroupNone, Sort: agentSortName}), "dog", "ant", "bee", "cat")
	m.togglePin("dog000000")
	m.togglePin("cat000000")
	m.togglePin("ant000000")
	l = list(agentView{Group: agentGroupNone, Sort: agentSortName})
	check("ant and cat pinned", l, "ant", "bee", "dog", "cat")
	if len(l.groups) != 1 || !l.groups[0].Pinned {
		t.Errorf("ant's team is not pinned with it: %v", l.groups)
	}
}

// The chevron folds a team and opens it. The numbers go to the rows there are,
// and a row folded away can not be renamed in place.
func TestATeamFoldsInTheSidebar(t *testing.T) {
	useEnglish(t)
	m := newShortcutsTestModel(t)
	signal.Set(m.sessions.Sessions, teamSessions())
	m.setAgentView(func(p *prefs) { p.AgentSort, p.AgentCompact = agentSortName, true })
	p := newShortcutsProbe(t, m)
	row := func(name string) (ggui.Rect, bool) {
		for _, f := range p.FindAll(ggui.RoleButton) {
			if f.Label == name && f.Rect.Origin.X < 200 && f.Rect.Origin.Y > 100 {
				return f.Rect, true
			}
		}
		return ggui.Rect{}, false
	}
	goes := func(chord, want string) {
		t.Helper()
		m.selectSession(pick(want == "ant000000", "cat000000", "ant000000"))
		p.Frame()
		p.Key(chord)
		p.Frame()
		if got := m.layout.peekActiveTab(); got != want {
			t.Fatalf("%s went to %s, want %s", chord, got, want)
		}
	}
	p.Frame()
	ant, _ := row("ant")
	bee, okBee := row("bee")
	cat, okCat := row("cat")
	if !okBee || !okCat || ant.Origin.Y >= bee.Origin.Y || bee.Origin.Y >= cat.Origin.Y {
		t.Fatalf("ant at %v, bee at %v, cat at %v", ant, bee, cat)
	}
	if math.Abs(ant.Size.H-cat.Size.H) > .01 || math.Abs(bee.Size.H-cat.Size.H) > .01 || ant.Origin.X != bee.Origin.X || ant.Origin.X != cat.Origin.X+teamFrameSide {
		t.Fatalf("the rows do not line up: ant %v, bee %v, cat %v", ant, bee, cat)
	}
	// Their card takes from the rows' margins: what is in them is in line.
	drawn := map[string]float64{} // where each text starts
	p.OnInspect(func(f *inspect.Frame) {
		f.DescribeAll()
		clear(drawn)
		for _, n := range f.Nodes {
			if n.Name == "Text" {
				drawn[n.Label] = n.Rect.Origin.X
			}
		}
	})
	p.Frame()
	at := func(text string) float64 {
		t.Helper()
		x, ok := drawn[text]
		if !ok {
			t.Fatalf("no %s in the list:\n%s", text, p.Semantics())
		}
		return x
	}
	labels := agentSlotLabels(signal.Peek(m.Prefs), nil)
	if a, c := at("ant"), at("cat"); math.Abs(a-c) > .01 {
		t.Fatalf("ant's name is at %v and cat's at %v", a, c)
	}
	if a, c := at(labels[1]), at(labels[3]); math.Abs(a-c) > .01 {
		t.Fatalf("bee's shortcut is at %v and cat's at %v", a, c)
	}
	goes("cmd+2", "bee000000")
	goes("cmd+4", "cat000000")

	p.Tap("Collapse team")
	p.Frame()
	if _, ok := row("bee"); ok {
		t.Fatalf("bee has a row in a folded team:\n%s", p.Semantics())
	}
	if _, ok := drawn["+2"]; !ok {
		t.Fatalf("the folded team does not say how many it hides: %v", drawn)
	}
	goes("cmd+2", "cat000000")
	if signal.Untrack(func() bool { return m.showsAgentRow("", "bee000000") }) {
		t.Fatal("bee would be renamed in a row that is not there")
	}

	p.Tap("Expand team")
	p.Frame()
	if _, ok := row("bee"); !ok {
		t.Fatalf("bee has no row in the team opened again:\n%s", p.Semantics())
	}
}

// A lead dragged takes its team with it, and an agent dragged in its team
// stays in it.
func TestATeamIsDraggedAsOne(t *testing.T) {
	for _, folded := range []bool{false, true} {
		t.Run(fmt.Sprintf("folded %v", folded), func(t *testing.T) {
			m := newShortcutsTestModel(t)
			signal.Set(m.sessions.Sessions, teamSessions())
			m.setAgentView(func(p *prefs) { p.AgentSort, p.AgentCompact = agentSortName, true })
			m.foldTeam("ant000000", folded)
			p := newShortcutsProbe(t, m)
			check := func(when string, want ...string) {
				t.Helper()
				l := signal.Untrack(func() agentList { return m.listAgents(newSidebarState(m), 0, signal.Peek(newSidebarState(m).view)) })
				if got := namesOf(l.ids()); !slices.Equal(got, want) {
					t.Fatalf("%s: %v, want %v", when, got, want)
				}
			}
			dragRow(t, p, sidebarRowAt(t, p, "ant"), sidebarRowAt(t, p, "cat").Add(ggui.Pt(0, 34)))
			check("ant dragged under cat", "cat", "ant", "bee", "dog")
			if folded {
				return
			}
			dragRow(t, p, sidebarRowAt(t, p, "dog"), sidebarRowAt(t, p, "bee").Add(ggui.Pt(0, -8)))
			check("dog dragged over bee", "cat", "ant", "dog", "bee")
			dragRow(t, p, sidebarRowAt(t, p, "cat"), sidebarRowAt(t, p, "bee").Add(ggui.Pt(0, 34)))
			check("cat dragged under the team", "ant", "dog", "bee", "cat")
		})
	}
}

// Grouped by project, an agent is under the heading of the project it works in,
// though its lead is in another. The lead's chevron folds them all.
func TestATeamAcrossProjectsKeepsTheProjects(t *testing.T) {
	m := newShortcutsTestModel(t)
	sessions := teamSessions()
	for i := range sessions {
		sessions[i].Project = []string{"/w/app", "/w/app", "/w/web", "/w/web"}[i]
		if i > 0 {
			sessions[i].ParentSessionId = sessions[0].Id
		}
	}
	signal.Set(m.sessions.Sessions, sessions)
	m.setAgentView(func(p *prefs) { p.AgentGroup, p.AgentSort, p.AgentCompact = agentGroupFolder, agentSortName, true })
	m.foldTeam(sessions[0].Id, true)
	st := newSidebarState(m)
	l := signal.Untrack(func() agentList { return m.listAgents(st, 0, signal.Peek(st.view)) })
	var got [][]string
	for _, g := range l.groups {
		got = append(got, namesOf(g.ids()))
	}
	if want := [][]string{{"ant", "bee"}, {"cat", "dog"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("the projects list %v, want %v", got, want)
	}
	if got, want := namesOf(l.rows()), []string{"ant"}; !slices.Equal(got, want) {
		t.Fatalf("with the team folded the rows are %v, want %v", got, want)
	}

	// Pinned, the lead takes along only those of its own project.
	signal.Update(m.Spaces, func(l spaceList) spaceList { l.Pinned = []string{sessions[0].Id}; return l })
	l = signal.Untrack(func() agentList { return m.listAgents(st, 0, signal.Peek(st.view)) })
	got = nil
	for _, g := range l.groups {
		got = append(got, namesOf(g.ids()))
	}
	if want := [][]string{{"ant", "bee"}, {"cat", "dog"}}; !l.groups[0].Pinned || !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("with the lead pinned the groups are %v, want %v", got, want)
	}
}

// A chat in no project folds the agents it started in several: their rows go,
// the projects' headings and counts stay, and opened each is back in its place.
func TestATeamFoldsAcrossProjects(t *testing.T) {
	home := setHome(t)
	m := noProjectModel(t)
	in := func(id, dir, lead string) *protocol.SessionInfo {
		return &protocol.SessionInfo{Id: id, Name: id, NodeId: "local", Agent: "claude", Project: dir, ParentSessionId: lead, State: protocol.StateRunning, Status: protocol.AgentIdle}
	}
	signal.Set(m.sessions.Sessions, []*protocol.SessionInfo{
		in("lead", home, ""), in("ant", "/w/notes", "lead"), in("bee", "/w/notes", "lead"), in("cat", "/w/notes", "bee"), in("dog", "/w/rain", "lead"),
	})
	m.setAgentView(func(p *prefs) { p.AgentSort, p.AgentGroup, p.AgentCompact = agentSortName, agentGroupFolder, true })
	p := newShortcutsProbe(t, m)
	type text struct {
		label string
		at    ggui.Rect
	}
	var texts []text
	p.OnInspect(func(f *inspect.Frame) {
		f.DescribeAll()
		texts = nil
		for _, n := range f.Nodes {
			if n.Name == "Text" {
				texts = append(texts, text{n.Label, n.Rect})
			}
		}
	})
	heading := func(name, count string) ggui.Point {
		t.Helper()
		p.Frame()
		for i := range len(texts) - 1 {
			if texts[i].label == name && texts[i+1].label == count {
				return texts[i].at.Center()
			}
		}
		t.Fatalf("no heading %s counting %s: %v", name, count, texts)
		return ggui.Point{}
	}
	check := func(when string, want ...string) {
		t.Helper()
		p.Frame()
		if got := signal.Untrack(m.slotTabs); !slices.Equal(got, want) {
			t.Fatalf("%s the rows are %v, want %v", when, got, want)
		}
		heading("notes", "3")
		heading("rain", "1")
	}
	check("open,", "lead", "ant", "bee", "cat", "dog")
	fold := func(name string) { // the lead's chevron, the first
		t.Helper()
		var top ggui.Found
		for _, f := range p.FindAll(ggui.RoleButton) {
			if f.Label == name && (top.Label == "" || f.Rect.Origin.Y < top.Rect.Origin.Y) {
				top = f
			}
		}
		if top.Label == "" {
			t.Fatalf("no %q:\n%s", name, p.Semantics())
		}
		p.Click(top.Center())
	}
	fold("Collapse team")
	check("folded,", "lead")
	if !slices.ContainsFunc(texts, func(x text) bool { return x.label == "+4" }) {
		t.Fatalf("it does not say how many it hides: %v", texts)
	}
	m.setAgentView(func(p *prefs) { p.AgentFilter = "waiting" })
	signal.Update(m.sessions.Sessions, func(all []*protocol.SessionInfo) []*protocol.SessionInfo {
		dog := in("dog", "/w/rain", "lead")
		dog.Status = protocol.AgentWaiting
		return append(slices.Clone(all[:4]), dog)
	})
	p.Frame()
	if got := signal.Untrack(m.slotTabs); !slices.Equal(got, []string{"dog"}) {
		t.Fatalf("those waiting are %v", got)
	}
	m.setAgentView(func(p *prefs) { p.AgentFilter = "" })
	check("folded again,", "lead")

	// A new session can be dropped on a project whose rows are all away.
	id, l := m.newLaunch(newSession{Agent: "claude", NodeID: "local", Project: home})
	m.setScope(scopeKey{})
	p.Frame()
	dragRow(t, p, sidebarRowAt(t, p, "New session"), heading("rain", "1"))
	m.setScope(scopeKey{})
	check("with a new session dropped on rain", "lead", id)
	if got := signal.Peek(l.Form).Project; got != "/w/rain" {
		t.Fatalf("it is to start in %s", got)
	}
	m.closeLaunch(id)
	m.setScope(scopeKey{})
	p.Frame()
	fold("Expand team")
	check("opened,", "lead", "ant", "bee", "cat", "dog")
	for _, id := range []string{"ant", "bee", "cat", "dog"} {
		if mv := m.moveOf(id); mv != nil {
			t.Fatalf("%s is moved to %s", id, mv.dir)
		}
	}
}

// Whoever spawned whom, whatever is folded and however they are listed, every
// agent is listed once, right after its lead or another of its team, and has a
// row unless its team is folded.
func TestTeamsLoseNoAgent(t *testing.T) {
	m := newShortcutsTestModel(t)
	st := newSidebarState(m)
	r := rand.New(rand.NewPCG(3, 38))
	for range 400 {
		var sessions []*protocol.SessionInfo
		n := 1 + r.IntN(9)
		folded := map[string]bool{}
		id := func(i int) string { return fmt.Sprintf("s%d", i) }
		for i := range n {
			s := &protocol.SessionInfo{Id: id(i), NodeId: "n1", Agent: []string{"claude", "codex"}[r.IntN(2)], Project: []string{"/w/a", "/w/b"}[r.IntN(2)], State: protocol.StateRunning,
				Status: []string{"", protocol.AgentWorking, protocol.AgentWaiting}[r.IntN(3)]}
			if r.IntN(3) > 0 {
				s.ParentSessionId = id(r.IntN(n)) // itself, or in a ring, too
			}
			sessions = append(sessions, s)
			folded[s.Id] = r.IntN(4) == 0
		}
		signal.Set(m.sessions.Sessions, sessions)
		signal.Set(m.sessions.FoldedTeams, folded)
		signal.Update(m.Spaces, func(l spaceList) spaceList { l.Pinned = []string{id(r.IntN(2 * n))}; return l }) // half the time none
		v := agentView{Group: agentGroups[r.IntN(len(agentGroups))], Sort: agentSorts[r.IntN(len(agentSorts))]}
		l := signal.Untrack(func() agentList { return m.listAgents(st, 0, v) })
		if got, want := slices.Sorted(slices.Values(l.ids())), sessionIDs(sessions); !slices.Equal(got, want) {
			t.Fatalf("%v lists %v of %v", v, got, want)
		}
		for _, g := range l.groups {
			ids := g.ids()
			for i, id := range ids {
				if lead := l.leads[id]; lead != "" && (i == 0 || ids[i-1] != lead && l.leads[ids[i-1]] != lead) {
					t.Fatalf("%v: %s is not with its lead %s in %v", v, id, lead, ids)
				}
			}
			for _, s := range g.Sessions {
				if v.Group == agentGroupFolder && !g.Pinned && g.Key != sectionID(nil, s) {
					t.Fatalf("%s of %s is listed in %q", s.Id, s.Project, g.Key)
				}
			}
		}
		rows := l.rows()
		if got := signal.Untrack(func() []string { return m.listedRows(l, nil) }); !slices.Equal(got, rows) {
			t.Fatalf("%v draws %v, want %v", v, got, rows)
		}
		// Who is folded away is so under a lead that has a row, to be opened by.
		away := map[string]bool{}
		for _, lead := range rows {
			for _, id := range l.foldedUnder(lead) {
				away[id] = true
			}
		}
		for _, id := range l.ids() {
			if slices.Contains(rows, id) == away[id] {
				t.Fatalf("%v: %s has a row: %v, folded under one that has: %v", v, id, !away[id], away[id])
			}
		}
		if v.Group == agentGroupFolder {
			var pinned []string // with those a pinned lead takes along
			if l.groups[0].Pinned {
				pinned = l.groups[0].ids()
			}
			family := indexSessions(sessions)
			for _, id := range l.ids() {
				for _, lead := range family.ancestors(id) {
					apart := slices.Contains(family.ancestors(lead), id) || l.leads[lead] != "" ||
						slices.Contains(pinned, id) && !slices.Contains(pinned, lead)
					if !apart && !l.leading(lead) {
						t.Fatalf("%s has no chevron for %s", lead, id)
					}
					if !apart && folded[lead] && !away[id] {
						t.Fatalf("%s has a row though %s is folded", id, lead)
					}
				}
			}
		}
		signal.Set(m.sessions.FoldedTeams, nil)
		if open := signal.Untrack(func() agentList { return m.listAgents(st, 0, v) }); !slices.Equal(open.rows(), l.ids()) {
			t.Fatalf("%v: opened, the rows are %v, want %v", v, open.rows(), l.ids())
		}
	}
}
