package gui

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/app/gui/skin"
	"github.com/ironpark/mako/internal/app/gui/surface"
	"github.com/ironpark/mako/internal/speech"
)

// How dictation looks: a microphone among the composer's buttons, whose bar
// gives way to the voice while there is one, in the same height, and then
// the words in the draft, which fade into those a style makes of them.

// phaseOf is how far session id's dictation is, idle for another's.
func (m *model) phaseOf(id string) ggui.Readable[dictationPhase] {
	return ggui.Distinct(ggui.Map(m.dictation.shown(), func(v dictationView) dictationPhase {
		return pick(v.Session == id, v.Phase, dictationIdle)
	}), func(a, b dictationPhase) bool { return a == b })
}

// dictationBar is bar, the composer's, or the voice's while one is heard.
func dictationBar(m *model, id string, compact bool, bar ggui.Widget) ggui.Widget {
	if !speech.Supported {
		return bar
	}
	barred := ggui.Distinct(ggui.Map(m.phaseOf(id), dictationPhase.barred), func(a, b bool) bool { return a == b })
	return crossfade(barred, func(on bool) ggui.Widget {
		if on {
			return voiceBar(m, id, compact)
		}
		return bar
	})
}

// voiceBar is as high as the composer's bar: its round button and icon
// buttons are the same.
func voiceBar(m *model, id string, compact bool) ggui.Widget {
	phase := m.phaseOf(id)
	listening := ggui.Distinct(ggui.Map(phase, func(p dictationPhase) bool { return p == dictationListening }), func(a, b bool) bool { return a == b })
	var line ggui.Widget = surface.Widget(&voiceLine{m: m, phase: phase})
	if compact {
		line = widget.Box(line).Width(72)
	} else {
		line = widget.Expanded(line)
	}
	var says ggui.Widget = ggui.View(m.dictation.shown(), func(v dictationView) ggui.Widget {
		if v.Phase == dictationTranscribing {
			return arrive(widget.Text(T("Transcribing…")).Size(13).Color(skin.Muted).NoWrap())
		}
		return muted(widget.Text(fmt.Sprintf("%d:%02d", v.Seconds/60, v.Seconds%60)).Size(11.5).Font(ggui.DefaultMonoFont()).NoWrap())
	})
	if !compact {
		// As wide for either, so that the line keeps its length.
		says = widget.Box(widget.Row(says).Justify(widget.JustifyEnd)).MinWidth(92)
	}
	cancel := ui.Tooltip(ui.ButtonWith(icon("x").Size(16).Color(skin.Muted), func(ggui.UI) { m.cancelDictation() }).
		Ghost().Pad(5).Radius(8).Name(T("Cancel")), T("Cancel"))
	finish := ui.Tooltip(roundButton("check", T("Finish dictating"), func() { m.dictate(id) }, ggui.Not(listening)), T("Finish dictating"))
	row := []ggui.Widget{line, says}
	if !compact {
		row = append(row, dictationStyleMenu(m, id))
	}
	return widget.Row(append(row, cancel, finish)...).Gap(6).Align(widget.AlignCenter)
}

// dictationStyleLabels are the styles' names, in English for T.
var dictationStyleLabels = map[speech.Style]string{
	speech.AsSpoken:    "As spoken",
	speech.Engineering: "Engineering",
	speech.Debug:       "Debug",
	speech.Signature:   "Signature",
}

// dictationStyleMenu is a chip as the model's and the permission's are.
func dictationStyleMenu(m *model, id string) ggui.Widget {
	style := ggui.Distinct(ggui.Map(m.Prefs, dictationStyle), func(a, b speech.Style) bool { return a == b })
	return ggui.View(style, func(current speech.Style) ggui.Widget {
		chip := composerChip("", T(dictationStyleLabels[current]), true)
		return composerMenuTrigger(ui.MenuWith(chip, m.dictationStyles(id)...).Width(220).Name(T("Dictation style")))
	})
}

// dictationStyles are the entries that choose a style, for the dictation
// still in box id's draft too, or write that again in the same one. The
// user's own is written where it is chosen, so it has one entry and not two.
func (m *model) dictationStyles(id string) []ui.MenuEntry {
	current := dictationStyle(signal.Peek(m.Prefs))
	var items []ui.MenuEntry
	if current != speech.AsSpoken && m.redictates(id) {
		items = append(items, ui.MenuItem(T("Write it again"), func(ggui.UI) { m.redictate(id) }).
			Leading(icon("refresh-cw").Size(14)), ui.MenuSeparator())
	}
	for _, s := range speech.Styles {
		if s == speech.Signature {
			items = append(items, ui.MenuSeparator(),
				ui.MenuItem(T(dictationStyleLabels[s]), func(ggui.UI) { signal.Set(m.dictation.signs(), id) }).
					Leading(icon("sliders-horizontal").Size(14)).Checked(s == current))
			continue
		}
		items = append(items, ui.MenuItem(T(dictationStyleLabels[s]), func(ggui.UI) {
			m.setDictationStyle(s)
			m.redictate(id)
		}).Checked(s == current))
	}
	return items
}

func (m *model) setDictationStyle(s speech.Style) {
	signal.Update(m.Prefs, func(p prefs) prefs { p.DictationStyle = string(s); return p })
}

// signatureDialog asks, over box id, how the user wants their words written,
// and has them written so from then on.
func signatureDialog(m *model, id string) ggui.Widget {
	open := ggui.Bind(func(read ggui.Read) bool {
		return read.Get(m.dictation.signs()) == id
	}, func(turn ggui.UI, v bool) {
		if !v && turn.Peek(m.dictation.signs()) == id {
			turn.Set(m.dictation.signs(), "")
		}
	})
	form := ggui.If(open, func() ggui.Widget {
		text := ggui.State(signal.Peek(m.Prefs).DictationSignature)
		save := func(turn ggui.UI) {
			own := strings.TrimSpace(turn.Peek(text))
			signal.Update(m.Prefs, func(p prefs) prefs {
				p.DictationSignature, p.DictationStyle = own, string(speech.Signature)
				return p
			})
			turn.Set(open, false)
			m.redictate(id)
		}
		example, _ := dictationInstructions(prefs{}, speech.Signature) // what an empty one does
		return widget.Column(
			ui.TextField(text).Multiline().Lines(6).Name(T("Signature")).Placeholder(example),
			widget.Row(
				ui.Button(T("Cancel"), func(turn ggui.UI) { turn.Set(open, false) }).Outline(),
				ui.Button(T("Save"), save),
			).Gap(8).Justify(widget.JustifyEnd),
		).Gap(16).Stretch()
	})
	return surface.Present(open, ui.Dialog(T("Signature"), skin.ScrollControls(form)).
		Description(T("Your writing style.")).Width(420))
}

// dictationButton is the microphone. While a style is put on what was said
// it turns, and keeps the words as they are when pressed; after that, a
// button beside it brings them back.
func dictationButton(m *model, id string, disabled ggui.Readable[bool]) ggui.Widget {
	return ggui.If(m.dictates(), func() ggui.Widget { return dictationControls(m, id, disabled) })
}

func dictationControls(m *model, id string, disabled ggui.Readable[bool]) ggui.Widget {
	draft := m.dictationBox(id).draft
	undoable := ggui.Distinct(ggui.Combine(m.dictation.shown(), draft, func(v dictationView, draft string) bool {
		_, ok := m.unrewritten(id, draft)
		return ok && !v.Phase.busy()
	}), func(a, b bool) bool { return a == b })
	undo := ggui.If(undoable, func() ggui.Widget {
		label := T("Put back what I said")
		return widget.Transition(ui.Tooltip(ui.ButtonWith(icon("undo-2").Size(16).Color(skin.Muted), func(ggui.UI) {
			if said, ok := m.unrewritten(id, signal.Peek(draft)); ok {
				signal.Set(draft, said)
			}
		}).Ghost().Pad(5).Radius(8).Name(label).BindDisabled(disabled), label)).Fade().Slide(6, 0).Duration(motionDuration)
	})
	type look struct{ writing, elsewhere bool }
	now := ggui.Distinct(ggui.Map(m.dictation.shown(), func(v dictationView) look {
		here := v.Session == id
		return look{writing: here && v.Phase > dictationTranscribing, elsewhere: !here && v.Phase.busy()}
	}), func(a, b look) bool { return a == b })
	microphone := crossfade(now, func(l look) ggui.Widget {
		if l.writing {
			label := T("Rewriting… Press to keep what you said")
			return ui.Tooltip(ui.ButtonWith(ui.Spinner().Size(16).Color(skin.AccentBright), func(ggui.UI) { m.cancelDictation() }).
				Ghost().Pad(5).Radius(8).Name(label), label)
		}
		label, off := T("Dictate"), disabled
		if l.elsewhere {
			label, off = T("Dictating to another session"), ggui.Const(true)
		}
		mic := ui.Tooltip(hoverZoom(ui.ButtonWith(icon("mic").Size(16).Color(skin.Muted), func(ggui.UI) { m.dictate(id) }).
			Ghost().Pad(5).Radius(8).Name(label).BindDisabled(off)), label)
		return ui.ContextMenuFunc(mic, func() []ui.MenuEntry { return m.dictationStyles(id) })
	})
	return widget.Row(undo, microphone).Gap(6).Align(widget.AlignCenter)
}

// dictatedText is editor, the draft's, which dims while a style is put on
// what was said, and fades out and in as its words change.
func dictatedText(m *model, id string, editor ggui.Widget) ggui.Widget {
	return ggui.Component(func(ggui.Build) ggui.Widget {
		shown := ggui.TweenOf(ggui.Map(m.phaseOf(id), func(p dictationPhase) float64 {
			switch p {
			case dictationSwapping:
				return 0
			case dictationRewriting:
				return 0.5
			}
			return 1
		}), motionDuration).Easing(ggui.EaseInOut)
		return widget.Opacity(editor, 1).BindOpacity(shown)
	})
}

// dictationNotice is the line over session id's draft for what dictation
// needs, or why it failed, empty without either, and the dialog for the
// user's signature.
func dictationNotice(m *model, id string) ggui.Widget {
	notice := ggui.Reactive(func() ggui.Widget {
		view := signal.Get(m.dictation.shown())
		if view.Session != id {
			return widget.EmptyBox()
		}
		button := func(label string, fn func()) ggui.Widget {
			return ui.ButtonWith(widget.Text(label).Size(12).NoWrap(), func(ggui.UI) { fn() }).Ghost().Pad(2, 6).Radius(6).Name(label)
		}
		dismiss := button(T("Dismiss"), func() { m.showDictation(dictationView{}) })
		choose := button(T("Choose another"), m.showDictationSettings)
		var text string
		var actions []ggui.Widget
		switch {
		case view.Phase == dictationNoWhisper:
			var download bool
			if text, download = whisperStatus(signal.Get(m.dictation.gettingWhisper())); download {
				actions = []ggui.Widget{button(T("Download"), m.getWhisper), choose}
			}
			actions = append(actions, dismiss)
		case view.Setup:
			text, actions = view.Note, []ggui.Widget{button(T("Settings"), m.showDictationSettings), dismiss}
		case view.Note != "":
			text, actions = view.Note, []ggui.Widget{dismiss}
		default:
			return widget.EmptyBox()
		}
		row := append([]ggui.Widget{widget.Expanded(muted(widget.Text(text).Size(12)))}, actions...)
		return widget.Row(row...).Gap(4).Align(widget.AlignCenter)
	})
	return widget.Stack(notice, signatureDialog(m, id))
}

func gigabytes(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/1e9) }

const (
	voiceHeight = 24.0
	voiceStroke = 1.5
	// The line swells with a sound, and settles more slowly after it.
	voiceAttack  = 60 * time.Millisecond
	voiceRelease = 160 * time.Millisecond
)

// voiceMotion is how the voice's line moves. It is the dictation's and not
// the widget's, so that a composer built anew shows the line where it was.
type voiceMotion struct {
	last time.Time
	t    float64 // seconds it has moved for
	loud swell   // how far the voice moves the line, 0 to 1
	work swell   // and how far the ripple does
}

func (v *voiceMotion) step(now time.Time, heard float64, working bool) {
	if v.last.IsZero() {
		v.last = now
	}
	since := now.Sub(v.last)
	v.last = now
	v.t += since.Seconds()
	v.loud.follow(heard, since)
	v.work.follow(pick(working, 1.0, 0.0), since)
}

// A swell is a value that follows another as a damped spring does: its speed
// changes without a jump too, however suddenly the other does.
type swell struct{ at, speed float64 }

func (s *swell) follow(to float64, since time.Duration) {
	pull := 1 / pick(to > s.at, voiceAttack, voiceRelease).Seconds()
	dt := since.Seconds()
	off := s.at - to
	push := (s.speed + pull*off) * dt
	left := math.Exp(-pull * dt)
	s.at = to + (off+push)*left
	s.speed = (s.speed - pull*push) * left
}

// voiceLine is a string at rest in silence, which the voice sets waving.
// While the voice is transcribed a ripple runs along it.
type voiceLine struct {
	m     *model
	phase ggui.Readable[dictationPhase]
	path  ggui.Path

	ink     color.Color
	reduced bool
}

func (l *voiceLine) Layout(c ggui.Constraints, env ggui.Env) ggui.Size {
	l.ink, l.reduced = ggui.ResolveColor(skin.Muted, env), env.ReducedMotion()
	return c.Constrain(ggui.Sz(c.MaxW, voiceHeight))
}

func (l *voiceLine) Paint(dst *ggui.Canvas, r ggui.Rect) {
	working := signal.Peek(l.phase) == dictationTranscribing
	heard := 0.0
	if run := l.m.dictation.run; !working && run != nil && run.rec != nil {
		heard = run.rec.Level()
	}
	now := ggui.FrameTime()
	if !working || !l.reduced {
		now = ggui.Now() // every frame the display has, so none is uneven
	}
	v := &l.m.dictation.voice
	v.step(now, heard, working)
	l.draw(v, r)
	dst.StrokePath(&l.path, voiceStroke, l.ink)
}

// draw has l's path be the line in r, as curves through points on it.
func (l *voiceLine) draw(v *voiceMotion, r ggui.Rect) {
	t := pick(l.reduced, 0, v.t)
	width := r.Size.W
	middle, reach := r.Origin.Y+r.Size.H/2, (r.Size.H-voiceStroke)/2
	at := func(x float64) float64 {
		y := v.loud.at*wave(x, width, t) + v.work.at*ripple(x, width, t)
		return middle + reach*min(max(y, -1), 1)
	}
	step := width / math.Ceil(max(width, 1)/5)
	l.path.Reset()
	l.path.MoveTo(r.Origin.X, middle)
	x, y := step, at(step)
	for x+step < width-step/2 {
		nx, ny := x+step, at(x+step)
		l.path.QuadTo(r.Origin.X+x, y, r.Origin.X+(x+nx)/2, (y+ny)/2)
		x, y = nx, ny
	}
	l.path.QuadTo(r.Origin.X+x, y, r.Origin.X+width, middle)
}

// wave is where a string width wide, held at both ends, is at x after t
// seconds, from -1 to 1: two long waves that run the same way, one a little
// faster, so that it flows and does not repeat itself.
func wave(x, width, t float64) float64 {
	length := min(width/2, 90)
	turn := 2 * math.Pi * x / length
	return math.Sin(math.Pi*x/width) * (0.65*math.Sin(turn-t*7) + 0.35*math.Sin(turn*0.62-t*5.2+1))
}

// ripple is a short wave that runs the string's width, over and over.
func ripple(x, width, t float64) float64 {
	const lap = 1.6           // seconds
	reach := min(width/4, 48) // points to each side
	at := math.Mod(t/lap, 1)*(width+4*reach) - 2*reach
	off := (x - at) / reach
	return 0.45 * math.Sin(math.Pi*x/width) * math.Exp(-off*off) * math.Cos(2.4*off)
}
