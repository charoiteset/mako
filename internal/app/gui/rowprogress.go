package gui

import (
	"cmp"
	"image/color"
	"math"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/app/gui/skin"
	"github.com/ironpark/mako/internal/app/gui/surface"
	"github.com/ironpark/mako/internal/wire/protocol"
)

// An agent's row fills with green, from its left edge, as the agent tells
// how much of its job is done (the MCP tool report_progress), unless the user
// turned that off, or in the colour they picked, in Settings ▸ Appearance.
// Once the job is finished the fill is a little stronger, and stronger again
// once its work is merged and the session can go, each in a colour of its own
// if the user picked one.

const (
	// fullRowFor is how long the row of a finished job stays full when its
	// agent's status tells nothing of whether the user has looked at it, and
	// staleRowAfter how long a job not finished is believed without a word.
	fullRowFor    = 30 * time.Minute
	staleRowAfter = 12 * time.Hour

	// The motion is a short glide to each new share: as a step is told of,
	// and every rowCreepEvery while a job is expected to end at a known time.
	rowFillDuration = 250 * time.Millisecond
	rowFillRadius   = 8
	// The fill is a quiet tint under the row's text, and ends in a soft edge.
	rowFillOpacity = 0.16
	// A finished job's row stands out a little more than one under way.
	rowDoneOpacity = 0.26
	// One that can be deleted stands out the most, and is still a tint.
	rowMergedOpacity = 0.36
	rowFillEdge      = 36

	// rowCreep is how much of the rest the fill may cover before the agent
	// tells of more, and rowCreepEvery how often it is drawn further.
	rowCreep      = 0.9
	rowCreepEvery = 2 * time.Second
)

var (
	rowFillSlot    = ggui.NewSlot[*ggui.Motion]("agent row progress")
	rowStageSlot   = ggui.NewSlot[*ggui.Motion]("agent row stage")
	rowFillPainted func(id string, share float64) // test hook, nil in production
)

// rowFillID is what the fill's motion is kept under as rows are rebuilt.
type rowFillID struct{ session string }

// jobShare is how much of its job s's agent has done as of now, 0 to 1, and
// 0 when it told of none or that was too long ago. A finished job fills the
// row until the user has looked at the agent, which unread says they have not.
// One told of only in part shows while the agent is on its turn, waiting on
// the user included: many end a turn without telling of the last step, and
// their row would look at work for hours.
func jobShare(s *protocol.SessionInfo, unread bool, now time.Time) float64 {
	p := s.GetJobProgress()
	if p.GetTotal() == 0 || s.GetState() != protocol.StateRunning {
		return 0
	}
	share := min(float64(p.GetDone())/float64(p.GetTotal()), 1)
	at := protocol.TimeOf(p.GetAt())
	switch {
	case share == 1 && s.GetStatus() != "":
		return pick(unread || protocol.AtWork(s.GetStatus()), 1.0, 0.0)
	case s.GetStatus() != "" && s.GetStatus() != protocol.AgentWaiting && !protocol.AtWork(s.GetStatus()):
		return 0
	case now.Sub(at) > pick(share == 1, fullRowFor, staleRowAfter):
		return 0
	}
	// Between reports it goes on toward the end the agent expects, ever
	// slower, so that it neither stands still nor says done before the agent.
	if left := protocol.TimeOf(p.GetDue()).Sub(at); jobTimed(s) && left > 0 && now.After(at) {
		share += (1 - share) * rowCreep * (1 - math.Exp(-float64(now.Sub(at))/float64(left)))
	}
	return share
}

// jobTimed reports whether s's agent is at a job that is expected to end at
// a known time.
func jobTimed(s *protocol.SessionInfo) bool {
	p := s.GetJobProgress()
	return p.GetDue() != nil && p.GetDone() < p.GetTotal() && s.GetState() == protocol.StateRunning && protocol.AtWork(s.GetStatus())
}

// jobLeft says how long the rest of s's job is expected to take as of now,
// "" when nothing tells.
func jobLeft(s *protocol.SessionInfo, now time.Time) string {
	if !jobTimed(s) || now.Sub(protocol.TimeOf(s.GetJobProgress().GetAt())) > staleRowAfter {
		return ""
	}
	left := protocol.TimeOf(s.GetJobProgress().GetDue()).Sub(now)
	switch minutes := int(math.Ceil(left.Minutes())); {
	case left <= 0:
		return T("overdue")
	case left < time.Minute:
		return T("<1m left")
	case minutes < 60:
		return Tf("~%dm left", minutes)
	case minutes < 24*60:
		return Tf("~%dh %dm left", minutes/60, minutes%60)
	default:
		return Tf("~%dd left", int(math.Ceil(left.Hours()/24)))
	}
}

// rowProgress fills what is behind child, session id's row. With keepDone the
// row of an agent that finished its turn is full, looked at or not, and
// whether or not it told of its last step.
func rowProgress(m *model, id string, keepDone bool, child ggui.Widget) ggui.Widget {
	p := signal.Get(ggui.Map(m.Prefs, func(p prefs) rowFillPrefs {
		return rowFillPrefs{p.AgentProgress, p.AgentProgressColor, p.AgentDoneColor, p.AgentMergedColor}
	}))
	if !p.On {
		return child
	}
	// Subscribe to minute ticks so finished and stale fills expire in Space
	// windows too, where rows do not read the minute clock for age labels.
	m.sessions.minute()
	m.sessions.isUnread(id) // and to the user looking at the agent, which clears a full one
	return surface.Widget(&rowFill{child: child, id: id, fill: rowFillColor(p.Color), done: rowDoneColor(p.Color, p.Done), merged: rowMergedColor(p.Color, p.Done, p.Merged), share: func() rowShare { return rowShareOf(m, id, keepDone) }, timed: func() bool {
		s, _ := m.session(id)
		return jobTimed(s)
	}})
}

// rowShareOf is how far the row of session id is filled now.
func rowShareOf(m *model, id string, keepDone bool) rowShare {
	s, _ := m.session(id)
	resting := !protocol.AtWork(s.GetStatus()) && !waitsOnUser(s)
	if resting && protocol.WorkSettled(s) {
		return rowShare{Of: 1, Stage: rowMerged} // until it is deleted or at work again
	}
	if keepDone && s.GetState() == protocol.StateRunning && s.GetStatus() == protocol.AgentDone && !waitsOnUser(s) {
		return rowShare{Of: 1, Stage: rowDone}
	}
	now := m.sessions.peekMinute()
	if jobTimed(s) {
		now = time.Now()
	}
	share := rowShare{Of: jobShare(s, m.sessions.peekUnread()[id], now)}
	if resting && share.Of == 1 {
		share.Stage = rowDone
	}
	return share
}

// rowStage is how settled an agent's work is.
type rowStage int

const (
	rowAtWork rowStage = iota // also one wrapping up, or waiting on the user
	rowDone                   // through with the job
	rowMerged                 // and the session can be deleted
)

// rowShare is how far a row is filled.
type rowShare struct {
	Of float64
	// Stage is what the fill tells besides.
	Stage rowStage
}

// rowFillPrefs is what the user set of the fill.
type rowFillPrefs struct {
	On     bool
	Color  string
	Done   string // "" for Color
	Merged string // "" for Done
}

// rowFillColor is the colour of hex, or the theme's green for none.
func rowFillColor(hex string) color.Color {
	if c, ok := skin.ParseHex(hex); ok {
		return c
	}
	return skin.DiffAdded
}

// rowDoneColor is the colour of a finished row: done, or fill's for none.
func rowDoneColor(fill, done string) color.Color {
	return rowFillColor(cmp.Or(done, fill))
}

// rowMergedColor is the colour of a row that can be deleted: merged, or a
// finished one's for none.
func rowMergedColor(fill, done, merged string) color.Color {
	return rowDoneColor(fill, cmp.Or(merged, done))
}

// progressColorPicker picks the fill's colour: the theme's green, one of
// the looks' colours, or any as a hex.
func progressColorPicker(m *model) ggui.Widget {
	return fillColorPicker(m, T("Fill colour"), T("Theme's green"),
		func(prefs) color.Color { return skin.DiffAdded },
		func(p *prefs) *string { return &p.AgentProgressColor })
}

// doneColorPicker picks the colour of a finished job's row: that of the
// fill, unless another is chosen.
func doneColorPicker(m *model) ggui.Widget {
	return fillColorPicker(m, T("Colour when done"), T("Same as the fill"),
		func(p prefs) color.Color { return rowFillColor(p.AgentProgressColor) },
		func(p *prefs) *string { return &p.AgentDoneColor })
}

// mergedColorPicker picks the colour of a row whose agent's work is merged:
// that of a finished one, unless another is chosen.
func mergedColorPicker(m *model) ggui.Widget {
	return fillColorPicker(m, T("Colour when merged"), T("Same as when done"),
		func(p prefs) color.Color { return rowDoneColor(p.AgentProgressColor, p.AgentDoneColor) },
		func(p *prefs) *string { return &p.AgentMergedColor })
}

// fillColorPicker picks the colour at field, saved as soon as it is whole.
// The first swatch, called unset, clears it, and shows what fallback gives.
func fillColorPicker(m *model, name, unset string, fallback func(prefs) color.Color, field func(*prefs) *string) ggui.Widget {
	value := ggui.State(*field(new(signal.Peek(m.Prefs))))
	signal.Watch(value, func(s string) {
		if c, ok := skin.ParseHex(s); ok {
			s = skin.HexString(c)
		} else if s != "" {
			return
		}
		signal.Update(m.Prefs, func(p prefs) prefs { *field(&p) = s; return p })
	})
	type choice struct {
		now   string
		unset color.Color
	}
	now := ggui.Map(m.Prefs, func(p prefs) choice { return choice{*field(&p), fallback(p)} })
	swatches := ggui.View(now, func(now choice) ggui.Widget {
		swatch := func(c color.Color, hex, label string) ggui.Widget {
			face := widget.Box(widget.Center(widget.EmptyBox().Size(14, 14).Radius(7).Fill(c))).Size(24, 24).Radius(12)
			if hex == now.now {
				face = face.Border(1.5, skin.Fg)
			}
			return ui.ButtonWith(face, func(turn ggui.UI) { turn.Set(value, hex) }).Ghost().Pad(0).Radius(12).Name(label)
		}
		w := []ggui.Widget{swatch(now.unset, "", unset)}
		for _, c := range lookColors {
			if c.Name != "green" {
				w = append(w, swatch(c.Color, skin.HexString(color.RGBAModel.Convert(c.Color).(color.RGBA)), T(c.Label)))
			}
		}
		return widget.Row(w...).Gap(4)
	})
	return widget.Row(swatches,
		widget.Box(ui.TextField(value).Placeholder("#6cc08a").Name(name)).Width(96),
	).Gap(10).Align(widget.AlignCenter)
}

type rowFill struct {
	child  ggui.Widget
	id     string
	fill   color.Color
	done   color.Color // what fill turns to once the job is finished
	merged color.Color // and once the session can be deleted
	share  func() rowShare
	timed  func() bool    // the share grows with time; nil for never
	tints  [3]color.Color // fill, done and merged in the theme of the window, let through, by rowStage
	motion time.Duration

	painted func(share float64) // for tests, nil otherwise
}

func (f *rowFill) Layout(c ggui.Constraints, env ggui.Env) ggui.Size {
	f.tints = [3]color.Color{
		rowAtWork: dotColor(ggui.ResolveColor(f.fill, env), rowFillOpacity),
		rowDone:   dotColor(ggui.ResolveColor(f.done, env), rowDoneOpacity),
		rowMerged: dotColor(ggui.ResolveColor(f.merged, env), rowMergedOpacity),
	}
	f.motion = env.Motion(rowFillDuration)
	return ggui.MeasureWidget(f.child, c, env)
}

func (f *rowFill) Paint(dst *ggui.Canvas, r ggui.Rect) {
	if f.timed != nil && f.timed() {
		ggui.WakeAt(ggui.FrameTime().Add(rowCreepEvery))
	}
	to, at := f.share(), ggui.Anchor{ID: rowFillID{f.id}}
	share := dst.Ease(at, rowFillSlot, to.Of, f.motion)
	stage := dst.Ease(at, rowStageSlot, float64(to.Stage), f.motion)
	from := min(int(stage), len(f.tints)-2)
	tint := ggui.LerpColor(f.tints[from], f.tints[from+1], stage-float64(from))
	if f.painted != nil {
		f.painted(share)
	}
	if rowFillPainted != nil {
		rowFillPainted(f.id, share)
	}
	switch w := r.Size.W * share; {
	case w >= r.Size.W:
		dst.FillRoundRect(r, rowFillRadius, tint)
	case w > 0:
		edge := min(rowFillEdge, w/2)
		g := ggui.LinearGradient(0,
			ggui.GradientStop{Offset: 0, Color: tint},
			ggui.GradientStop{Offset: 1 - edge/w, Color: tint},
			ggui.GradientStop{Offset: 1, Color: dotColor(tint, 0)})
		dst.ClipRoundRect(r, rowFillRadius, func(dst *ggui.Canvas) {
			dst.FillGradientRect(ggui.Rct(r.Origin, ggui.Sz(w, r.Size.H)), g)
		})
	}
	dst.Paint(f.child, r)
}
