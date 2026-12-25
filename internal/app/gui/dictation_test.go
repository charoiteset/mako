package gui

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/speech"
	"github.com/ironpark/mako/internal/wire/config"
	"github.com/ironpark/mako/internal/wire/protocol"
)

func TestDictatedWordsFollowTheDraft(t *testing.T) {
	for _, tc := range [][3]string{
		{"", "add a button", "add a button"},
		{"First,", "add a button", "First, add a button"},
		{"First:\n", "add a button", "First:\nadd a button"},
	} {
		if got := withDictated(tc[0], tc[1]); got != tc[2] {
			t.Errorf("withDictated(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestDictationNamesPutTheConversationsFilesFirst(t *testing.T) {
	names := dictationNames("/work/app", []string{"a/aaa.go", "b/composerbar.go", "c/composerbar.go"},
		[]*protocol.ChatMessage{{Text: "I changed composerbar.go"}})
	want := []string{"Mako", "Claude Code", "Codex", "app", "composerbar.go", "aaa.go"}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	if got := clipNames(names, len("Mako, Claude Code, ")); !slices.Equal(got, want[:2]) {
		t.Fatalf("clipped = %q", got)
	}
}

func TestPutBackWhatWasSaid(t *testing.T) {
	m := &model{}
	last := &m.dictation.rewritten
	last.session, last.said, last.written = "s", "um add a button", "Add a button."
	if got, ok := m.unrewritten("s", "First. Add a button. Then stop."); !ok || got != "First. um add a button Then stop." {
		t.Errorf("unrewritten = %q, %v", got, ok)
	}
	if _, ok := m.unrewritten("other", "Add a button."); ok {
		t.Error("put back in another session's draft")
	}
	if _, ok := m.unrewritten("s", "Add a big button."); ok {
		t.Error("put back over words edited since")
	}
}

// withDictationPlugin gives m the plugin, on, with a prompt for each style.
func withDictationPlugin(t *testing.T, m *model) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("MAKO_HOME", home)
	dir := filepath.Join(home, "plugins", dictationPlugin, "prompts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, s := range speech.Styles {
		if s.Rewrites() {
			if err := os.WriteFile(filepath.Join(dir, string(s)+".md"), []byte("Write it as "+string(s)+".\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, State: protocol.PluginRunning}})
}

// dictationProbe shows the composer's bar of a session "s" on this machine.
func dictationProbe(t *testing.T) (*model, *ggui.Probe) {
	t.Helper()
	if !speech.Supported {
		t.Skip("no dictation on this system")
	}
	useEnglish(t)
	m := newModel(config.Default(), "")
	withDictationPlugin(t, m)
	signal.Set(m.sessions.Sessions, []*protocol.SessionInfo{{Id: "s", NodeId: "local", Agent: "claude", State: protocol.StateRunning}})
	state := m.chatState("s")
	p := ggui.ProbeBuilder(func() ggui.Widget {
		bar := composerBar(m, "s", state, widget.TextInput(ggui.State("")), ggui.State(false), false)
		return widget.Column(dictationNotice(m, "s"),
			dictationBar(m, "s", false, widget.Row(widget.Expanded(bar.controls), bar.actions)))
	}, ggui.Sz(800, 500))
	t.Cleanup(p.Close)
	m.post = p.Post
	p.Frame()
	return m, p
}

func TestTheVoiceTakesTheComposersBar(t *testing.T) {
	m, p := dictationProbe(t)
	has := func(name string) func() bool {
		return func() bool { p.Frame(); _, ok := p.Semantics().Find(ggui.RoleButton, name); return ok }
	}
	if !has("Dictate")() || !has("Send")() {
		t.Fatalf("no microphone beside Send:\n%s", p.Semantics())
	}
	m.showDictation(dictationView{Session: "s", Phase: dictationListening})
	probeUntil(t, p, "the voice's bar", has("Finish dictating"))
	probeUntil(t, p, "the composer's bar gone", func() bool { return !has("Send")() })

	menu, ok := p.Semantics().Find(ggui.RoleMenu, "Dictation style")
	if !ok {
		t.Fatalf("no menu of styles while talking:\n%s", p.Semantics())
	}
	p.Click(menu.Rect.Center())
	p.Frame()
	for _, s := range speech.Styles {
		if _, ok := p.Semantics().Find(ggui.RoleMenuItem, dictationStyleLabels[s]); !ok {
			t.Errorf("the menu lacks %q", s)
		}
	}
	item, _ := p.Semantics().Find(ggui.RoleMenuItem, "Engineering")
	p.Click(item.Rect.Center())
	p.Frame()
	if got := dictationStyle(signal.Peek(m.Prefs)); got != speech.Engineering {
		t.Fatalf("style = %q, want %q", got, speech.Engineering)
	}

	m.showDictation(dictationView{Session: "other", Phase: dictationListening})
	probeUntil(t, p, "the microphone taken", func() bool {
		p.Frame()
		b, ok := p.Semantics().Find(ggui.RoleButton, "Dictating to another session")
		return ok && b.Disabled
	})
}

func TestRewrittenWordsTakeThePlaceOfThoseSaid(t *testing.T) {
	m, p := dictationProbe(t)
	swap := func(draft string) {
		run := &dictationRun{id: "s", box: m.dictationBox("s"), cancel: func() {}, dir: t.TempDir()}
		m.dictation.run = run
		m.setComposerDraft("s", draft)
		m.fadeDraft(run, func(d string) (string, bool) { return replaceLast(d, "um add a button", "Add a button.") },
			func() { m.endDictation(run, "") })
		if got := m.composerDraft("s"); got != draft {
			t.Errorf("draft = %q before it faded out", got)
		}
		probeUntil(t, p, "the dictation over", func() bool { p.Frame(); return m.dictation.run == nil })
	}
	swap("First. um add a button")
	if got := m.composerDraft("s"); got != "First. Add a button." {
		t.Errorf("draft = %q", got)
	}
	swap("I typed over it")
	if got := m.composerDraft("s"); got != "I typed over it" {
		t.Errorf("an edited draft became %q", got)
	}
}

func TestTheVoiceLineStaysWithinItsEnds(t *testing.T) {
	for _, width := range []float64{72, 300, 900} {
		for i := range 200 {
			at := float64(i) / 20
			for x := 0.0; x <= width; x += 2 {
				for _, y := range []float64{wave(x, width, at), ripple(x, width, at)} {
					if !(math.Abs(y) <= 1) {
						t.Fatalf("at %v of %v after %v s the line is at %v", x, width, at, y)
					}
				}
			}
			for _, x := range []float64{0, width} {
				if y := math.Abs(wave(x, width, at)) + math.Abs(ripple(x, width, at)); y > 1e-9 {
					t.Fatalf("the line's end moved to %v", y)
				}
			}
		}
	}
}

// A meter jumps from one reading to the next, ten times a second or so. The
// line must not, whatever the pace of the display.
func TestTheVoiceLineSwellsWithoutAJump(t *testing.T) {
	for _, rate := range []int{30, 60, 120} {
		var s swell
		frame := time.Second / time.Duration(rate)
		top, fastest, last := 0.0, 0.0, 0.0
		for i := range 4 * rate {
			heard := pick(i*10/rate%4 < 2, 1.0, 0.1)
			s.follow(heard, frame)
			fastest = max(fastest, math.Abs(s.at-last)/frame.Seconds())
			top, last = max(top, s.at), s.at
			if s.at < -0.01 || s.at > 1.01 {
				t.Fatalf("at %d Hz the line overshot to %v", rate, s.at)
			}
		}
		if top < 0.8 || fastest > 8 {
			t.Errorf("at %d Hz it reached %v, at up to %v a second", rate, top, fastest)
		}
		for range rate {
			s.follow(0, frame)
		}
		if s.at > 0.02 {
			t.Errorf("a second of silence leaves it at %v", s.at)
		}
	}
}

func TestTheVoiceLineOutlivesItsWidget(t *testing.T) {
	m := &model{}
	m.dictation.voice = voiceMotion{t: 3, loud: swell{at: 0.8}}
	shape := func() ggui.Rect {
		l := &voiceLine{m: m, phase: ggui.Const(dictationListening)}
		l.draw(&m.dictation.voice, ggui.Rct(ggui.Pt(0, 0), ggui.Sz(400, voiceHeight)))
		return l.path.Bounds()
	}
	if a, b := shape(), shape(); a != b || a.Size.H < 4 {
		t.Errorf("the line went from %v to %v as its widget was built anew", a, b)
	}
}

func TestTheMicrophonesMenuChoosesAStyle(t *testing.T) {
	m, p := dictationProbe(t)
	mic, ok := p.Semantics().Find(ggui.RoleButton, "Dictate")
	if !ok {
		t.Fatalf("no microphone:\n%s", p.Semantics())
	}
	p.ClickButton(mic.Rect.Center(), ggui.MouseButtonRight)
	p.Frame()
	item, ok := p.Semantics().Find(ggui.RoleMenuItem, "Debug")
	if !ok {
		t.Fatalf("no styles on a right click:\n%s", p.Semantics())
	}
	p.Click(item.Rect.Center())
	p.Frame()
	if got := dictationStyle(signal.Peek(m.Prefs)); got != speech.Debug {
		t.Fatalf("style = %q, want %q", got, speech.Debug)
	}
}

func TestANewSessionsPromptTakesDictation(t *testing.T) {
	if !speech.Supported {
		t.Skip("no dictation on this system")
	}
	useEnglish(t)
	m := newModel(config.Default(), "")
	withDictationPlugin(t, m)
	l := m.openNew("n", "/work/a")
	id := m.layout.peekActiveTab()
	p := ggui.ProbeBuilder(func() ggui.Widget { return launchView(m, id) }, ggui.Sz(900, 700))
	t.Cleanup(p.Close)
	m.post = p.Post
	has := func(name string) func() bool {
		return func() bool { p.Frame(); _, ok := p.Semantics().Find(ggui.RoleButton, name); return ok }
	}
	probeUntil(t, p, "the microphone", has("Dictate"))

	m.showDictation(dictationView{Session: id, Phase: dictationListening})
	probeUntil(t, p, "the voice's bar", has("Finish dictating"))
	probeUntil(t, p, "the options gone", func() bool { return !has("Start session")() })

	run := &dictationRun{id: id, box: m.dictationBox(id), cancel: func() {}, dir: t.TempDir()}
	if run.box.root != (fileRoot{Node: "n", Path: "/work/a"}) {
		t.Errorf("names are read from %+v", run.box.root)
	}
	m.dictation.run = run
	m.fadeDraft(run, func(d string) (string, bool) { return withDictated(d, "Add a button."), true },
		func() { m.endDictation(run, "") })
	probeUntil(t, p, "the words", func() bool { p.Frame(); return signal.Peek(l.Form).Prompt == "Add a button." })
	probeUntil(t, p, "the options back", has("Start session"))

	signal.Set(l.Starting, true)
	if run.box.open() {
		t.Error("a session already starting takes more words")
	}
}

func TestTheFourthStyleIsTheUsersOwn(t *testing.T) {
	m, p := dictationProbe(t)
	press := func(role ggui.Role, name string, button ggui.MouseButton) {
		t.Helper()
		var at ggui.Point
		probeUntil(t, p, name, func() bool {
			p.Frame()
			n, ok := p.Semantics().Find(role, name)
			at = n.Rect.Center()
			return ok
		})
		p.ClickButton(at, button)
		p.Frame()
	}
	press(ggui.RoleButton, "Dictate", ggui.MouseButtonRight)
	press(ggui.RoleMenuItem, "Signature", ggui.MouseButtonLeft)
	press(ggui.RoleTextField, "Signature", ggui.MouseButtonLeft)
	p.Text("Answer as a haiku. ")
	press(ggui.RoleButton, "Save", ggui.MouseButtonLeft)

	got := signal.Peek(m.Prefs)
	own, err := dictationInstructions(got, speech.Signature)
	if dictationStyle(got) != speech.Signature || err != nil || !strings.Contains(own, "Answer as a haiku.") {
		t.Fatalf("style %q, signature %q, %v", got.DictationStyle, own, err)
	}
	got.DictationSignature = ""
	if text, err := dictationInstructions(got, speech.Signature); text != "Write it as signature." {
		t.Errorf("an empty signature is %q, %v, not the plugin's example", text, err)
	}
	if signal.Peek(m.dictation.signs()) != "" {
		t.Error("the dialog stayed open")
	}
}

func TestDictationBelongsToItsPlugin(t *testing.T) {
	m, p := dictationProbe(t)
	mic := func() bool { p.Frame(); _, ok := p.Semantics().Find(ggui.RoleButton, "Dictate"); return ok }
	probeUntil(t, p, "the microphone", mic)
	if text, err := dictationInstructions(prefs{}, speech.Debug); text != "Write it as debug." {
		t.Errorf("the debug prompt is %q, %v", text, err)
	}
	if text, err := dictationInstructions(prefs{}, speech.AsSpoken); text != "" || err != nil {
		t.Errorf("as spoken has %q, %v", text, err)
	}

	signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, State: protocol.PluginDisabled}})
	probeUntil(t, p, "no microphone", func() bool { return !mic() })
	signal.Set(m.plugins.List, nil)
	if probeUntil(t, p, "none without the plugin", func() bool { return !mic() }); signal.Peek(m.dictates()) {
		t.Error("the shortcut dictates without the plugin")
	}
	t.Setenv("MAKO_HOME", t.TempDir())
	if _, err := dictationInstructions(prefs{}, speech.Debug); err == nil {
		t.Error("a missing prompt goes unsaid")
	}
}

// withRewriter has words rewritten by a program that answers with the style
// it was asked for and the words, and returns those it has answered.
func withRewriter(t *testing.T) (asked func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "asked")
	script := `#!/bin/sh
prompt="$* $(cat)"
style=$(printf %s "$prompt" | sed -n 's/.*Write it as \([a-z]*\)\..*/\1/p' | head -1)
words=$(printf %s "$prompt" | sed -n '/^<dictation>$/{n;p;}' | head -1)
echo "[$style] $words" | tee -a "` + log + `"
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Fields(strings.ReplaceAll(string(b), " ", "_"))
	}
}

func TestTheLastDictationIsWrittenAgain(t *testing.T) {
	m, p := dictationProbe(t)
	choose := func(name string) {
		t.Helper()
		var mic ggui.Point
		probeUntil(t, p, "the microphone", func() bool {
			p.Frame()
			n, ok := p.Semantics().Find(ggui.RoleButton, "Dictate")
			mic = n.Rect.Center()
			return ok
		})
		p.ClickButton(mic, ggui.MouseButtonRight)
		p.Frame()
		item, ok := p.Semantics().Find(ggui.RoleMenuItem, name)
		if !ok {
			t.Fatalf("no %q on a right click:\n%s", name, p.Semantics())
		}
		p.Click(item.Rect.Center())
		p.Frame()
	}
	asked := withRewriter(t)
	m.dictation.rewritten = rewrittenDictation{session: "s", said: "um add a button", written: "Add a button."}
	m.setComposerDraft("s", "First. Add a button.")
	for _, tc := range [][2]string{
		{"Debug", "First. [debug] um add a button"},
		{"Write it again", "First. [debug] um add a button"},
		{"Engineering", "First. [engineering] um add a button"},
		{"As spoken", "First. um add a button"},
		{"Debug", "First. [debug] um add a button"},
	} {
		before := len(asked())
		choose(tc[0])
		probeUntil(t, p, tc[0], func() bool { p.Frame(); return m.dictation.run == nil })
		if got := m.composerDraft("s"); got != tc[1] {
			t.Errorf("%s made the draft %q, want %q (%q)", tc[0], got, tc[1], signal.Peek(m.dictation.shown()).Note)
		}
		if rewrote := len(asked()) > before; rewrote != (tc[0] != "As spoken") {
			t.Errorf("%s: asked a model = %v", tc[0], rewrote)
		}
	}

	choose("Signature")
	probeUntil(t, p, "the signature saved", func() bool {
		p.Frame()
		if n, ok := p.Semantics().Find(ggui.RoleButton, "Save"); ok {
			p.Click(n.Rect.Center())
		}
		return m.composerDraft("s") == "First. [signature] um add a button" && m.dictation.run == nil
	})

	m.setComposerDraft("s", "") // as sending it does
	choose("Engineering")
	if m.dictation.run != nil || m.composerDraft("s") != "" {
		t.Error("a dictation already sent was written again")
	}
}
