package gui

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/mako/internal/agent/agentspec"
	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/app/gui/skin"
	"github.com/ironpark/mako/internal/speech"
	"github.com/ironpark/mako/internal/wire/config"
	"github.com/ironpark/mako/internal/wire/protocol"
)

// chooseEngine has the dictation plugin's settings name engine.
func chooseEngine(m *model, engine dictationEngine, groqKey bool) {
	signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, State: protocol.PluginRunning, Settings: []*protocol.PluginSetting{
		{Key: engineSetting, Type: "select", Value: string(engine)},
		{Key: groqKeySetting, Type: "secret", Set: groqKey},
	}}})
}

func TestTheSettingChoosesTheEngine(t *testing.T) {
	m := newModel(config.Default(), "")
	if got := m.dictationEngine(); got != engineBuiltIn {
		t.Errorf("without the plugin's settings: %q", got)
	}
	for set, want := range map[dictationEngine]dictationEngine{
		engineWhisper: engineWhisper, engineBuiltIn: engineBuiltIn, engineGroq: engineGroq, "gone": engineBuiltIn, "": engineBuiltIn,
	} {
		chooseEngine(m, set, false)
		if got := m.dictationEngine(); got != want {
			t.Errorf("%q chose %q, want %q", set, got, want)
		}
	}
}

func TestTheSettingChoosesTheRewritersModel(t *testing.T) {
	m, _ := dictationProbe(t)
	dir := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\ncat >/dev/null\necho \""+name+" $*\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range []string{"claude", "codex"} { // as the user's sessions may be
		a := m.cfg.Agents[name]
		a.Permission = agentspec.PermissionYOLO
		m.cfg.Agents[name] = a
	}
	for set, want := range map[string][]string{
		"":                       {"claude ", "--model sonnet"},
		"Haiku":                  {"claude ", "--model sonnet"},
		"gone/some-model":        {"claude ", "--model sonnet"},
		"claude/claude-opus-5-6": {"claude ", "--model claude-opus-5-6"},
		"codex/gpt-6-sol":        {"codex ", "gpt-6-sol", "-s read-only", "--disable shell_tool"},
	} {
		signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, Settings: []*protocol.PluginSetting{{Key: modelSetting, Type: "string", Value: set}}}})
		asked, err := speech.Rewrite(t.Context(), m.cfg.Agents, m.dictationModel(), "Tidy it.", "um hi")
		if err != nil {
			t.Errorf("%q: %v", set, err)
		}
		for _, part := range want {
			if !strings.Contains(asked, part) {
				t.Errorf("%q asked %q, want %q in it", set, asked, part)
			}
		}
		if strings.Contains(asked, "dangerously") {
			t.Errorf("%q asked with approvals off: %q", set, asked)
		}
	}
}

func TestTheModelsOfEveryAgentAreListed(t *testing.T) {
	m, _ := dictationProbe(t)
	signal.Set(m.sessions.Agents, []string{"claude", "codex", "shell"})
	signal.Set(m.settings.AgentCatalogs, map[string][]*protocol.AgentModel{
		"claude": {{Id: "claude-opus-5-6", Name: "Opus 5.6"}},
		"codex":  {{Id: "gpt-6-sol", Name: "GPT-6-Sol"}},
	})
	for value, shown := range map[string]string{
		"": autoModel, "claude/claude-opus-5-6": "Opus 5.6", "codex/gpt-6-sol": "GPT-6-Sol", "codex/unlisted": "unlisted",
	} {
		signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, State: protocol.PluginRunning, Settings: []*protocol.PluginSetting{
			{Key: modelSetting, Type: "string", Label: "Model", Value: value},
		}}})
		p := ggui.ProbeBuilder(func() ggui.Widget { return installedAddons(m) }, ggui.Sz(800, 900))
		t.Cleanup(p.Close)
		p.Frame()
		field, ok := p.Semantics().Find(ggui.RoleCombobox, "Model")
		if !ok || field.Value != shown {
			t.Errorf("%q is shown as %q (found: %v), want %q", value, field.Value, ok, shown)
		}
	}
}

func TestWhatEachEngineLacks(t *testing.T) {
	m, _ := dictationProbe(t)
	dir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if lacks, ok := engineBuiltIn.lacks(m); !ok || !lacks.Setup {
		t.Errorf("the built-in engine without its program: %+v, %v", lacks, ok)
	}
	engine := filepath.Join(dir, "plugins", dictationPlugin, "engine")
	if err := os.MkdirAll(engine, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, program := range []string{"apple-speech", "windows-speech.ps1"} {
		if err := os.WriteFile(filepath.Join(engine, program), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if speech.BuiltIn(engine) != nil {
		if lacks, ok := engineBuiltIn.lacks(m); ok {
			t.Errorf("the built-in engine with its program lacks %+v", lacks)
		}
		if engineGroq.spare() == nil {
			t.Error("the built-in engine does not stand in for Groq")
		}
	}
	if engineWhisper.spare() != nil || engineBuiltIn.spare() != nil {
		t.Error("an engine on this machine has a spare")
	}
	if lacks, ok := engineWhisper.lacks(m); !ok || lacks.Phase != dictationNoWhisper {
		t.Errorf("Whisper without its model: %+v, %v", lacks, ok)
	}

	chooseEngine(m, engineGroq, false)
	if lacks, ok := engineGroq.lacks(m); !ok || !lacks.Setup {
		t.Errorf("Groq without a key: %+v, %v", lacks, ok)
	}
	chooseEngine(m, engineGroq, true)
	if lacks, ok := engineGroq.lacks(m); ok {
		t.Errorf("Groq with a key lacks %+v", lacks)
	}
}

func TestWhisperIsOfferedUntilItIsHere(t *testing.T) {
	m, _ := dictationProbe(t) // a home of its own, without Whisper
	if _, download := whisperStatus(whisperView{}); !download {
		t.Error("no download of what is not here")
	}
	if _, download := whisperStatus(whisperView{Getting: true}); download {
		t.Error("a second download beside the first")
	}
	if text, download := whisperStatus(whisperView{Problem: "no internet"}); text != "no internet" || !download {
		t.Errorf("after a failure: %q, %v", text, download)
	}
	p := engineSettings(t, m)
	click(t, p, ggui.RoleButton, "Speech engine")
	probeUntil(t, p, "Whisper's download in the list", func() bool {
		p.Frame()
		_, ok := p.Semantics().Find(ggui.RoleButton, "Download Whisper")
		_, del := p.Semantics().Find(ggui.RoleButton, "Delete Whisper")
		return ok && !del
	})
}

// engineSettings is the dictation plugin's card, with its list of engines.
func engineSettings(t *testing.T, m *model) *ggui.Probe {
	t.Helper()
	signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, State: protocol.PluginRunning, Settings: []*protocol.PluginSetting{
		{Key: engineSetting, Type: "select", Label: "Speech engine", Value: string(engineWhisper), Options: []string{"Built in", "Whisper", "Groq"}},
	}}})
	p := ggui.ProbeBuilder(func() ggui.Widget { return widget.Stack(installedAddons(m), confirmDialog(m)) }, ggui.Sz(800, 900))
	t.Cleanup(p.Close)
	return p
}

func click(t *testing.T, p *ggui.Probe, role ggui.Role, name string) {
	t.Helper()
	var at ggui.Rect
	probeUntil(t, p, name, func() bool {
		p.Frame()
		n, ok := p.Semantics().Find(role, name)
		at = n.Rect
		return ok
	})
	p.Click(at.Center())
	p.Frame()
}

func TestWhisperIsDeletedFromTheList(t *testing.T) {
	m, _ := dictationProbe(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "whisper-server"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	path, err := speech.ModelPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(speech.ModelSize), f.Close()); err != nil { // sparse: it takes no space
		t.Fatal(err)
	}
	p := engineSettings(t, m)
	click(t, p, ggui.RoleButton, "Speech engine")
	click(t, p, ggui.RoleButton, "Delete Whisper")
	if !speech.HasModel() {
		t.Fatal("deleted without asking")
	}
	click(t, p, ggui.RoleButton, "Delete")
	if speech.HasModel() {
		t.Error("Whisper is still here")
	}
	click(t, p, ggui.RoleButton, "Speech engine")
	probeUntil(t, p, "the download again", func() bool {
		p.Frame()
		_, ok := p.Semantics().Find(ggui.RoleButton, "Download Whisper")
		return ok
	})
}

// The model's download is answered by a server of the test's own, which sends
// a little and then waits, as a slow one does.
func TestADownloadIsStoppedByItsIcon(t *testing.T) {
	m, _ := dictationProbe(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "whisper-server"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = was })
	asked := make(chan struct{}, 2)
	http.DefaultClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		asked <- struct{}{}
		body, w := io.Pipe()
		context.AfterFunc(r.Context(), func() { w.CloseWithError(r.Context().Err()) })
		go func() { _, _ = w.Write(make([]byte, 1000)) }()
		return &http.Response{StatusCode: http.StatusOK, Body: body, Request: r}, nil
	})
	p := engineSettings(t, m)
	m.post = p.Post
	path, err := speech.ModelPath()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // stopped, it can be started again
		click(t, p, ggui.RoleButton, "Speech engine")
		click(t, p, ggui.RoleButton, "Download Whisper")
		<-asked
		click(t, p, ggui.RoleButton, "Speech engine")
		click(t, p, ggui.RoleButton, "Stop downloading")
		probeUntil(t, p, "the download offered again", func() bool {
			p.Frame()
			_, ok := p.Semantics().Find(ggui.RoleButton, "Download Whisper")
			return ok
		})
		if v := signal.Peek(m.dictation.gettingWhisper()); v != (whisperView{}) {
			t.Errorf("after stopping: %+v", v)
		}
		if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 0 {
			t.Errorf("left behind: %v", left)
		}
		signal.Set(m.dictation.choosingEngine(), false)
		p.Frame()
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestANoticeLeadsToTheEngines(t *testing.T) {
	m, p := dictationProbe(t)
	chooseEngine(m, engineGroq, false)
	m.dictate("s")
	var at ggui.Rect
	probeUntil(t, p, "the way to the settings", func() bool {
		p.Frame()
		b, ok := p.Semantics().Find(ggui.RoleButton, "Settings")
		at = b.Rect
		return ok
	})
	p.Click(at.Center())
	p.Frame()
	if !m.settings.showingSection(pluginsSection) || signal.Peek(m.settings.Target).Title != dictationPlugin {
		t.Errorf("shows %q, %+v", signal.Peek(m.settings.Section), signal.Peek(m.settings.Target))
	}

	m.showDictation(dictationView{Session: "s", Phase: dictationNoWhisper})
	probeUntil(t, p, "another engine beside the download", func() bool {
		p.Frame()
		_, download := p.Semantics().Find(ggui.RoleButton, "Download")
		_, other := p.Semantics().Find(ggui.RoleButton, "Choose another")
		return download && other
	})
}

func TestTheSettingsLineUp(t *testing.T) {
	m, _ := dictationProbe(t)
	signal.Set(m.plugins.List, []*protocol.PluginInfo{{Id: dictationPlugin, State: protocol.PluginRunning, Settings: []*protocol.PluginSetting{
		{Key: engineSetting, Type: "select", Label: "Speech engine", Value: "Built in", Options: []string{"Built in", "Whisper", "Groq"}},
		{Key: groqKeySetting, Type: "secret", Label: "Groq API key"},
		{Key: modelSetting, Type: "string", Label: "Model"},
	}}})
	p := ggui.ProbeBuilder(func() ggui.Widget {
		return ggui.WithEnv(skin.Theme(skin.Dark).Apply, installedAddons(m))
	}, ggui.Sz(800, 900))
	t.Cleanup(p.Close)
	p.Frame()
	model, ok := p.Semantics().Find(ggui.RoleCombobox, "Model")
	if !ok {
		t.Fatal("no list of models")
	}
	engine, ok := p.Semantics().Find(ggui.RoleButton, "Speech engine")
	if !ok {
		t.Fatal("no list of engines")
	}
	key, ok := p.Semantics().Find(ggui.RoleTextField, "Groq API key")
	if !ok {
		t.Fatal("no field for the key")
	}
	for name, r := range map[string]ggui.Rect{"engine": engine.Rect, "key": key.Rect} {
		if r.Origin.X != model.Rect.Origin.X || r.Size != model.Rect.Size {
			t.Errorf("the %s is at %v, the model at %v", name, r, model.Rect)
		}
	}
}
