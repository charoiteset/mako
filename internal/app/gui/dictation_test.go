package gui

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
		label := dictationStyleLabels[s]
		if s == speech.Signature {
			label = "Customize signature…"
		}
		if _, ok := p.Semantics().Find(ggui.RoleMenuItem, label); !ok {
			t.Errorf("the menu lacks %q", s)
		}
	}
	item, _ := p.Semantics().Find(ggui.RoleMenuItem, "Engineering prompt")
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
	const width = 300.0
	for i := range 200 {
		at := float64(i) / 20
		for x := 0.0; x <= width; x += 2 {
			if y := vibration(x, width, at); math.Abs(y) > 1 || math.IsNaN(y) {
				t.Fatalf("vibration(%v, %v) = %v", x, at, y)
			}
		}
		if y := vibration(0, width, at); y != 0 {
			t.Fatalf("the line's end moved to %v", y)
		}
	}
	loud := follow(0, 1, voiceAttack*3, voiceAttack)
	if loud < 0.9 || follow(1, 0, voiceAttack, voiceRelease) < 0.8 {
		t.Error("the line does not rise fast and settle slowly")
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
	item, ok := p.Semantics().Find(ggui.RoleMenuItem, "Debug prompt")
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
	press(ggui.RoleMenuItem, "Customize signature…", ggui.MouseButtonLeft)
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
