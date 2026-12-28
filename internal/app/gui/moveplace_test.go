package gui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/wire/protocol"
	shared "github.com/ironpark/mako/internal/wire/workspace"
)

// spaceRows are the sessions the sidebar lists in space i, each with its folder.
func spaceRows(m *model, i int) []string {
	var out []string
	for _, g := range m.spaceSections(newSidebarState(m), i) {
		for _, s := range g.Sessions {
			out = append(out, s.GetId()+" "+s.GetProject())
		}
	}
	slices.Sort(out)
	return out
}

// Only the session that moves changes places: those it spawned, and those
// they spawned, stay in their projects and spaces while it waits, once it has
// moved, and when the move is taken back or goes somewhere else instead.
func TestMoveLeavesThoseItSpawned(t *testing.T) {
	lab, mog, far := dirKey("local", "/w/lab"), dirKey("local", "/w/mog"), dirKey("local", "/w/far")
	for _, kept := range []string{"", "auto", "helper", "auto2"} {
		for _, end := range []string{"moves", "cancelled", "elsewhere", "other space"} {
			t.Run(fmt.Sprintf("%s, kept %q", end, kept), func(t *testing.T) {
				home := setHome(t)
				child := func(id, project, parent string) *protocol.SessionInfo {
					s := idleIn(id, project)
					s.ParentSessionId, s.ParentNodeId = parent, "local"
					return s
				}
				auto := idleIn("auto", home)
				auto.Status = protocol.AgentWorking
				m, p, _, answers := moveRig(t, auto, child("now", "/w/lab", "auto"), child("fold", "/w/lab", "auto"),
					child("auto2", "/w/mog", "auto"), child("lost", "/w/mog", "auto2"), child("deep", "/w/mog", "lost"),
					child("helper", home, "auto"), idleIn("far", "/w/far"))
				hub := space{ID: "hub", Projects: []string{lab}}
				mogwa := space{ID: "mogwa", Projects: []string{mog}}
				if kept == "auto" { // which takes along those it spawned
					hub.Sessions = []string{shared.SessionKey("local", kept)}
				} else if kept != "" {
					mogwa.Sessions = []string{shared.SessionKey("local", kept)}
				}
				signal.Set(m.Spaces, spaceList{NoAll: true, Spaces: []space{hub, mogwa, {ID: "third", Projects: []string{far}}}})
				m.setSpace(1)
				places := func() (out [3][]string) {
					for i := range out {
						out[i] = spaceRows(m, i+1)
					}
					return out
				}
				was := places()
				check := func(when string, at int, row string) {
					t.Helper()
					want := was
					for i := range want {
						want[i] = slices.DeleteFunc(slices.Clone(was[i]), func(r string) bool { return r == "auto "+home })
					}
					want[at-1] = append(want[at-1], row)
					slices.Sort(want[at-1])
					if got := places(); fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("%s:\n got %q\nwant %q", when, got, want)
					}
				}
				drop := func(key, dir string) {
					m.moveSession("auto", sessionGroup{Key: key, NodeID: "local", Project: dir})
				}
				drop(lab, "/w/lab")
				check("waiting", 1, "auto /w/lab")
				at, dir := 1, "/w/lab"
				switch end {
				case "cancelled":
					m.cancelMove("auto")
					check("taken back", 1, "auto "+home)
					return
				case "elsewhere": // dropped where it is listed in a space that is not the project's
					dir = "/w/far"
					drop(far, dir)
				case "other space":
					at, dir = 3, "/w/far"
					m.setSpace(3)
					drop(far, dir)
				}
				check("waiting there", at, "auto "+dir)
				m.editSession("auto", func(s *protocol.SessionInfo) { s.Status = protocol.AgentIdle })
				now := time.Now().Add(time.Hour)
				m.checkMoves(now)
				m.checkMoves(now.Add(moveSettle))
				answers <- nil
				probeUntil(t, p, "the move", func() bool { s, _ := m.session("auto"); return s.GetProject() == dir })
				check("moved", at, "auto "+dir)
			})
		}
	}
}
