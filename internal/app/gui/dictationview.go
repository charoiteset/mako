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
	says := ggui.View(m.dictation.shown(), func(v dictationView) ggui.Widget {
		if v.Phase == dictationTranscribing {
			return arrive(widget.Text(T("Transcribing…")).Size(13).Color(skin.Muted).NoWrap())
		}
		return muted(widget.Text(fmt.Sprintf("%d:%02d", v.Seconds/60, v.Seconds%60)).Size(11.5).Font(ggui.DefaultMonoFont()).NoWrap())
	})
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
	speech.Engineering: "Engineering prompt",
	speech.Debug:       "Debug prompt",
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

// dictationStyles are the entries that choose a style. The user's own is
// written where it is chosen, so it has one entry and not two.
func (m *model) dictationStyles(id string) []ui.MenuEntry {
	current := dictationStyle(signal.Peek(m.Prefs))
	var items []ui.MenuEntry
	for _, s := range speech.Styles {
		if s == speech.Signature {
			items = append(items, ui.MenuSeparator(),
				ui.MenuItem(T("Customize signature…"), func(ggui.UI) { signal.Set(m.dictation.signs(), id) }).
					Leading(icon("sliders-horizontal").Size(14)).Checked(s == current))
			continue
		}
		items = append(items, ui.MenuItem(T(dictationStyleLabels[s]), func(ggui.UI) { m.setDictationStyle(s) }).
			Checked(s == current))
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
		var text string
		var actions []ggui.Widget
		switch {
		case view.Phase == dictationNoModel:
			text = Tf("Dictation needs a speech model, a download of %s. It runs on this Mac.", gigabytes(speech.ModelSize))
			actions = []ggui.Widget{button(T("Download"), func() { m.downloadSpeechModel(id) }), dismiss}
		case view.Phase == dictationDownloading:
			text = Tf("Downloading the speech model… %s of %s", gigabytes(view.Bytes), gigabytes(speech.ModelSize))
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
	voiceFrame  = time.Second / 60
	// The line takes up a sound at once and lets it ring out.
	voiceAttack  = 40 * time.Millisecond
	voiceRelease = 220 * time.Millisecond
)

// voiceLine is a string at rest in silence, which the voice sets vibrating.
// While the voice is transcribed a ripple runs along it.
type voiceLine struct {
	m     *model
	phase ggui.Readable[dictationPhase]
	path  ggui.Path

	start, last time.Time
	loud        float64 // how far the voice moves the line, 0 to 1
	work        float64 // and how far the ripple does

	ink     color.Color
	reduced bool
}

func (l *voiceLine) Layout(c ggui.Constraints, env ggui.Env) ggui.Size {
	l.ink, l.reduced = ggui.ResolveColor(skin.Muted, env), env.ReducedMotion()
	return c.Constrain(ggui.Sz(c.MaxW, voiceHeight))
}

func (l *voiceLine) Paint(dst *ggui.Canvas, r ggui.Rect) {
	now := ggui.FrameTime()
	if l.start.IsZero() {
		l.start, l.last = now, now
	}
	since := now.Sub(l.last)
	l.last = now
	working := signal.Peek(l.phase) == dictationTranscribing
	heard := 0.0
	if run := l.m.dictation.run; !working && run != nil && run.rec != nil {
		heard = run.rec.Level()
	}
	l.loud = follow(l.loud, heard, since, pick(heard > l.loud, voiceAttack, voiceRelease))
	l.work = follow(l.work, pick(working, 1.0, 0.0), since, voiceRelease)

	t := now.Sub(l.start).Seconds()
	if l.reduced {
		t = 0
	}
	const step = 2.0
	middle, reach := r.Origin.Y+r.Size.H/2, (r.Size.H-voiceStroke)/2
	l.path.Reset()
	l.path.MoveTo(r.Origin.X, middle)
	for x := step; x < r.Size.W; x += step {
		y := l.loud*vibration(x, r.Size.W, t) + l.work*ripple(x, r.Size.W, t)
		l.path.LineTo(r.Origin.X+x, middle+reach*min(max(y, -1), 1))
	}
	l.path.LineTo(r.Origin.X+r.Size.W, middle)
	dst.StrokePath(&l.path, voiceStroke, l.ink)
	if !working || !l.reduced {
		ggui.WakeAt(now.Add(voiceFrame))
	}
}

// follow moves v toward to, most of the way within pace.
func follow(v, to float64, since, pace time.Duration) float64 {
	return to + (v-to)*math.Exp(-float64(since)/float64(pace))
}

// vibration is where a string width wide, held at both ends, is at x after t
// seconds, from -1 to 1: waves of unlike lengths that run against each other,
// so that it never repeats itself.
func vibration(x, width, t float64) float64 {
	held := math.Sqrt(math.Sin(math.Pi * x / width))
	swell := 0.7 + 0.3*math.Sin(x/83-t*2.3)
	return held * swell * (0.55*math.Sin(x/9-t*13) + 0.3*math.Sin(x/5.5+t*17) + 0.15*math.Sin(x/17-t*7))
}

// ripple is a short wave that runs the string's width, over and over.
func ripple(x, width, t float64) float64 {
	const lap, reach = 1.5, 42.0 // seconds, and points to each side
	at := math.Mod(t/lap, 1)*(width+4*reach) - 2*reach
	off := (x - at) / reach
	return 0.45 * math.Exp(-off*off) * math.Sin(x/7-t*4)
}
