package gui

import (
	"image/color"
	"testing"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/widget"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/app/gui/skin"
	"github.com/ironpark/mako/internal/app/gui/surface"
	"github.com/ironpark/mako/internal/wire/protocol"
)

func TestJobShare(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	told := func(state string, done, total uint32, ago time.Duration) *protocol.SessionInfo {
		return &protocol.SessionInfo{State: state, JobProgress: &protocol.JobProgress{Done: done, Total: total, At: protocol.Time(now.Add(-ago))}}
	}
	for name, c := range map[string]struct {
		s    *protocol.SessionInfo
		want float64
	}{
		"none":        {&protocol.SessionInfo{State: protocol.StateRunning}, 0},
		"no session":  {nil, 0},
		"no steps":    {told(protocol.StateRunning, 0, 0, 0), 0},
		"started":     {told(protocol.StateRunning, 0, 4, 0), 0},
		"part way":    {told(protocol.StateRunning, 1, 4, time.Hour), 0.25},
		"quiet":       {told(protocol.StateRunning, 1, 4, staleRowAfter+time.Minute), 0},
		"finished":    {told(protocol.StateRunning, 4, 4, time.Minute), 1},
		"long done":   {told(protocol.StateRunning, 4, 4, fullRowFor+time.Minute), 0},
		"past total":  {told(protocol.StateRunning, 9, 4, 0), 1},
		"not running": {told(protocol.StateExited, 1, 4, 0), 0},
	} {
		if got := jobShare(c.s, false, now); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The row of a finished job stays full until the user opens the agent, and is
// plain from then on.
func TestAFinishedRowStaysFullUntilLookedAt(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	m := newShortcutsTestModel(t)
	m.sessions.advanceMinute(now)
	s := &protocol.SessionInfo{Id: "ant000000", Name: "ant", NodeId: "n1", Agent: "claude", Project: "/w/app", State: protocol.StateRunning, Status: protocol.AgentWorking,
		StateSeq: 1, JobProgress: &protocol.JobProgress{Done: 4, Total: 4, At: protocol.Time(now)}}
	poll := func() {
		next := []*protocol.SessionInfo{proto.CloneOf(s)}
		m.noteStatus(next)
		signal.Set(m.sessions.Sessions, next)
	}
	poll()
	var shown float64
	p := ggui.ProbeBuilder(func() ggui.Widget {
		return ggui.Reactive(func() ggui.Widget {
			return rowProgress(m, "ant000000", false, widget.EmptyBox().Size(200, 40))
		})
	}, ggui.Sz(200, 40))
	defer p.Close()
	prev := rowFillPainted
	rowFillPainted = func(_ string, share float64) { shown = share }
	t.Cleanup(func() { rowFillPainted = prev })
	settle := func() float64 {
		for range 3 {
			p.Advance(rowFillDuration + 50*time.Millisecond)
			p.Frame()
		}
		return shown
	}
	if got := settle(); got != 1 {
		t.Fatalf("while the agent wraps up the row is at %v, want full", got)
	}
	s.Status, s.StateSeq, s.AttentionSeq = protocol.AgentDone, 2, 2
	poll()
	m.sessions.advanceMinute(now.Add(48 * time.Hour))
	if got := settle(); got != 1 {
		t.Fatalf("two days on, not looked at, the row is at %v, want full", got)
	}
	s.SeenSeq = 2
	poll()
	if got := settle(); got != 0 {
		t.Fatalf("looked at, the row is at %v, want plain", got)
	}
}

// With an expected end, the fill creeps on between reports and the row says
// how long is left, while the agent works.
func TestATimedJobGoesOnBetweenReports(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := &protocol.SessionInfo{State: protocol.StateRunning, Status: protocol.AgentWorking,
		JobProgress: &protocol.JobProgress{Done: 1, Total: 4, At: protocol.Time(at), Due: protocol.Time(at.Add(10 * time.Minute))}}
	last := jobShare(s, false, at)
	if last != 0.25 {
		t.Fatalf("at the report the share is %v, want 0.25", last)
	}
	for _, after := range []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 10 * time.Minute, time.Hour, 5 * time.Hour} {
		got := jobShare(s, false, at.Add(after))
		if got < last || got == 0.25 || got >= 1 {
			t.Fatalf("after %v the share is %v, was %v", after, got, last)
		}
		last = got
	}
	for after, want := range map[time.Duration]string{0: "~10m left", 90 * time.Second: "~9m left", 570 * time.Second: "<1m left", 11 * time.Minute: "overdue", -80 * time.Minute: "~1h 30m left"} {
		if got := jobLeft(s, at.Add(after)); got != want {
			t.Errorf("after %v: %q, want %q", after, got, want)
		}
	}
	s.Status = protocol.AgentWaiting
	if jobShare(s, false, at.Add(time.Minute)) != 0.25 || jobLeft(s, at) != "" {
		t.Error("the job of an agent that waits goes on")
	}
	s.Status, s.JobProgress.Done = protocol.AgentWorking, 4
	if jobShare(s, false, at.Add(time.Minute)) != 1 || jobLeft(s, at) != "" {
		t.Error("a finished job is still timed")
	}
}

// A timed fill is drawn again by itself, without anything else to paint for.
func TestATimedRowFillWakesTheWindow(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	defer ggui.SetClock(func() time.Time { return now })()
	timed := true
	p := ggui.NewWindowProbe(func() ggui.Widget {
		return surface.Widget(&rowFill{child: widget.EmptyBox().Size(200, 40), id: "a", fill: rowFillColor(""), done: rowFillColor(""), share: func() rowShare { return rowShare{Of: 0.2} }, timed: func() bool { return timed }})
	}, ggui.Sz(200, 40))
	defer p.Close()
	if fr := p.Step(16 * time.Millisecond); fr.Wake.IsZero() {
		t.Fatal("a timed fill asks for no later frame")
	}
}

// The fill grows to what the agent tells next, goes on growing as its row is
// rebuilt meanwhile, and asks for no more frames once there.
func TestTheRowFillGrowsAsItsRowIsRebuilt(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	defer ggui.SetClock(func() time.Time { return now })()
	share, rebuilds := 0.2, ggui.State(0)
	var shown float64
	p := ggui.NewWindowProbe(func() ggui.Widget {
		return ggui.Reactive(func() ggui.Widget {
			signal.Get(rebuilds)
			return surface.Widget(&rowFill{child: widget.EmptyBox().Size(200, 40), id: "a", fill: rowFillColor(""), done: rowFillColor(""), share: func() rowShare { return rowShare{Of: share} }, painted: func(s float64) { shown = s }})
		})
	}, ggui.Sz(200, 40))
	defer p.Close()
	step := func() ggui.WindowFrame { now = now.Add(16 * time.Millisecond); return p.Step(16 * time.Millisecond) }
	step()
	if shown != 0.2 {
		t.Fatalf("a row first shown fills to %v, want 0.2 at once", shown)
	}
	share = 0.6
	last := shown
	for i := range 12 {
		signal.Set(rebuilds, i+1)
		step()
		if shown < last {
			t.Fatalf("the fill went back from %v to %v", last, shown)
		}
		last = shown
	}
	if last <= 0.2 || last >= 0.6 {
		t.Fatalf("the fill is at %v part way, want between 0.2 and 0.6", last)
	}
	rested := false
	for range 100 {
		if fr := step(); !fr.Next && fr.Wake.IsZero() {
			rested = true
			break
		}
	}
	if !rested || shown != 0.6 {
		t.Fatalf("rested=%v at %v, want at 0.6", rested, shown)
	}
}

// The settings turn the fill off and pick its colour; a colour that is none
// is the theme's green.
func TestTheRowFillFollowsTheSettings(t *testing.T) {
	if p := defaultPrefs(); !p.AgentProgress || rowFillColor(p.AgentProgressColor) != skin.DiffAdded {
		t.Fatal("the fill is not on, in the theme's green, by default")
	}
	p := defaultPrefs()
	p.AgentProgressColor = "nonsense"
	if got := p.normalized().AgentProgressColor; got != "" {
		t.Fatalf("a colour that is none is kept: %q", got)
	}
	p.AgentProgressColor = "#6aa7ff"
	if got := rowFillColor(p.normalized().AgentProgressColor); got != skin.Hex(0x6aa7ff) {
		t.Fatalf("the colour picked is not used: %v", got)
	}
	m := newShortcutsTestModel(t)
	signal.Update(m.Prefs, func(p prefs) prefs { p.AgentProgress = false; return p })
	row := widget.EmptyBox()
	if rowProgress(m, "a", false, row) != ggui.Widget(row) {
		t.Fatal("a row is filled with the setting off")
	}
}

// An agent that ends its turn without telling of the last steps leaves no part
// filled row behind, looked at or not. One that waits on the user keeps it,
// and one back at work has it again.
func TestAnUnfinishedRowClearsWhenTheTurnEnds(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for _, due := range []*timestamppb.Timestamp{nil, protocol.Time(at.Add(10 * time.Minute))} {
		s := &protocol.SessionInfo{State: protocol.StateRunning, JobProgress: &protocol.JobProgress{Done: 1, Total: 4, At: protocol.Time(at), Due: due}}
		for status, shows := range map[protocol.AgentStatus]bool{
			protocol.AgentWorking: true, protocol.AgentWaiting: true, protocol.AgentCompacting: true, "": true,
			protocol.AgentDone: false, protocol.AgentIdle: false, protocol.AgentError: false,
		} {
			s.Status = status
			for _, unread := range []bool{false, true} {
				if got := jobShare(s, unread, at.Add(time.Minute)); (got > 0) != shows {
					t.Errorf("status %q, unread %v, due %v: the row is at %v, want it filled: %v", status, unread, due, got, shows)
				}
			}
		}
	}
}

// Only a finished job's row takes the colour of done: not one whose agent
// still wraps up, waits on the user or has steps left.
func TestOnlyAFinishedRowIsDone(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		status   protocol.AgentStatus
		steps    uint32
		keepDone bool
		want     rowShare
	}{
		"part way":         {protocol.AgentWorking, 1, false, rowShare{Of: 0.25}},
		"wrapping up":      {protocol.AgentWorking, 4, false, rowShare{Of: 1}},
		"finished":         {protocol.AgentDone, 4, false, rowShare{Of: 1, Stage: rowDone}},
		"waiting":          {protocol.AgentWaiting, 4, false, rowShare{Of: 1}},
		"in a team":        {protocol.AgentDone, 1, true, rowShare{Of: 1, Stage: rowDone}},
		"tells no status":  {"", 4, false, rowShare{Of: 1, Stage: rowDone}},
		"ended unfinished": {protocol.AgentDone, 1, false, rowShare{}},
	} {
		m := newShortcutsTestModel(t)
		m.sessions.advanceMinute(now)
		next := []*protocol.SessionInfo{{Id: "ant000000", NodeId: "n1", Agent: "claude", State: protocol.StateRunning, Status: c.status, StateSeq: 2, AttentionSeq: 2,
			JobProgress: &protocol.JobProgress{Done: c.steps, Total: 4, At: protocol.Time(now)}}}
		m.noteStatus(next)
		signal.Set(m.sessions.Sessions, next)
		if got := rowShareOf(m, "ant000000", c.keepDone); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// The row of an agent whose work is merged says so, looked at or not, until
// the agent is at work again; one pull request left open holds it back.
func TestARowWithItsWorkMergedCanGo(t *testing.T) {
	prs := func(states ...string) *protocol.AgentWork {
		w := &protocol.AgentWork{}
		for _, state := range states {
			w.PullRequests = append(w.PullRequests, &protocol.AgentPullRequest{State: state})
		}
		return w
	}
	waved := func(w *protocol.AgentWork) *protocol.AgentWork { w.CanClose = true; return w }
	for name, c := range map[string]struct {
		state, status string
		work          *protocol.AgentWork
		want          rowShare
	}{
		"merged":              {protocol.StateRunning, protocol.AgentIdle, prs("merged"), rowShare{Of: 1, Stage: rowMerged}},
		"closed":              {protocol.StateRunning, protocol.AgentIdle, prs("closed"), rowShare{Of: 1, Stage: rowMerged}},
		"stopped":             {protocol.StateStopped, "", prs("merged"), rowShare{Of: 1, Stage: rowMerged}},
		"one open":            {protocol.StateRunning, protocol.AgentIdle, prs("merged", "open"), rowShare{}},
		"not read yet":        {protocol.StateRunning, protocol.AgentIdle, prs(""), rowShare{}},
		"open, said to close": {protocol.StateRunning, protocol.AgentIdle, waved(prs("open")), rowShare{}},
		"said to close":       {protocol.StateRunning, protocol.AgentIdle, waved(prs()), rowShare{Of: 1, Stage: rowMerged}},
		"at work again":       {protocol.StateRunning, protocol.AgentWorking, prs("merged"), rowShare{}},
		"waits on the user":   {protocol.StateRunning, protocol.AgentWaiting, prs("merged"), rowShare{}},
		"told nothing":        {protocol.StateRunning, protocol.AgentIdle, nil, rowShare{}},
	} {
		m := newShortcutsTestModel(t)
		signal.Set(m.sessions.Sessions, []*protocol.SessionInfo{{Id: "ant000000", NodeId: "n1", Agent: "claude", State: c.state, Status: c.status, AgentWork: c.work}})
		if got := rowShareOf(m, "ant000000", false); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// A finished row keeps the fill's colour until one of its own is picked.
func TestTheDoneColourFollowsTheFill(t *testing.T) {
	m := newShortcutsTestModel(t)
	done := func(fill, done string) color.Color {
		signal.Update(m.Prefs, func(p prefs) prefs {
			p.AgentProgressColor, p.AgentDoneColor = fill, done
			return p.normalized()
		})
		p := signal.Peek(m.Prefs)
		return rowDoneColor(p.AgentProgressColor, p.AgentDoneColor)
	}
	for _, c := range []struct {
		fill, done string
		want       color.Color
	}{
		{"", "", skin.DiffAdded},
		{"#6aa7ff", "", skin.Hex(0x6aa7ff)},
		{"#6aa7ff", "A993FF", skin.Hex(0xa993ff)},
		{"#6aa7ff", "nonsense", skin.Hex(0x6aa7ff)},
	} {
		if got := done(c.fill, c.done); got != c.want {
			t.Errorf("fill %q, done %q: %v, want %v", c.fill, c.done, got, c.want)
		}
	}
	if got := rowMergedColor("#6aa7ff", "#a993ff", ""); got != skin.Hex(0xa993ff) {
		t.Errorf("a merged row with no colour of its own is in %v, want the done one", got)
	}
}
