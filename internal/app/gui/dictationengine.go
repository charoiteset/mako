package gui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/mako/internal/agent"
	"github.com/ironpark/mako/internal/agent/agentspec"
	"github.com/ironpark/mako/internal/agent/registry"
	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/app/gui/skin"
	"github.com/ironpark/mako/internal/speech"
	"github.com/ironpark/mako/internal/wire/config"
	"github.com/ironpark/mako/internal/wire/protocol"
)

// A dictationEngine is what transcribes, as the dictation plugin's settings
// name it.
type dictationEngine string

const (
	engineBuiltIn dictationEngine = "Built in"
	engineWhisper dictationEngine = "Whisper"
	engineGroq    dictationEngine = "Groq"
)

// The dictation plugin's settings, and its command that gives Groq's key.
const (
	engineSetting  = "engine"
	modelSetting   = "model"
	groqKeySetting = "groq_key"
	groqKeyCommand = "groq-key"
)

func (m *model) dictationSetting(key string) *protocol.PluginSetting {
	for _, p := range signal.Peek(m.plugins.List) {
		if p.GetId() != dictationPlugin {
			continue
		}
		for _, s := range p.GetSettings() {
			if s.GetKey() == key {
				return s
			}
		}
	}
	return nil
}

// dictationEngine is the one the user chose, the system's own until they do.
func (m *model) dictationEngine() dictationEngine {
	switch e := dictationEngine(m.dictationSetting(engineSetting).GetValue()); e {
	case engineWhisper, engineGroq:
		return e
	}
	return engineBuiltIn
}

// dictationModel is the model the user chose to rewrite with, the zero one
// until they do.
func (m *model) dictationModel() speech.Model {
	return speech.ParseModel(m.dictationSetting(modelSetting).GetValue())
}

// lacks is what the user is told e cannot start without, false when it has
// all it needs.
func (e dictationEngine) lacks(m *model) (dictationView, bool) {
	switch {
	case e == engineBuiltIn && builtInSpeech() == nil:
		return dictationView{Setup: true, Note: T("This system's own speech recognition cannot be used. It needs macOS 26 or Windows, and the dictation plugin's engine folder.")}, true
	case e == engineGroq && !m.dictationSetting(groqKeySetting).GetSet():
		return dictationView{Setup: true, Note: T("Groq needs your API key. Add it in the dictation plugin's settings.")}, true
	case e == engineWhisper && !hasWhisper():
		return dictationView{Phase: dictationNoWhisper}, true
	}
	return dictationView{}, false
}

func (e dictationEngine) start(m *model) (speech.Engine, error) {
	switch e {
	case engineWhisper:
		return speech.StartWhisper()
	case engineGroq:
		return speech.Groq(m.groqKey), nil
	}
	if engine := builtInSpeech(); engine != nil {
		return engine, nil
	}
	return nil, errors.New("the system's own speech recognition is gone")
}

// spare is the engine that takes over from e, so that words said while there
// is no internet are not lost. Nil without one.
func (e dictationEngine) spare() speech.Engine {
	if e != engineGroq {
		return nil
	}
	return builtInSpeech()
}

// builtInSpeech is the system's own speech recognition, which the plugin has
// the programs to ask. Nil without one.
func builtInSpeech() speech.Engine {
	dir, err := config.Dir()
	if err != nil {
		return nil
	}
	return speech.BuiltIn(filepath.Join(dir, "plugins", dictationPlugin, "engine"))
}

func hasWhisper() bool { return speech.HasWhisper() && speech.HasModel() }

// whisperView is how getting Whisper goes.
type whisperView struct {
	Getting bool
	Bytes   int64  // of the model, 0 while its program is installed
	Problem string // why it did not work
	Deleted bool   // it was here, and the user deleted it
}

func (d *dictationState) gettingWhisper() *ggui.StateValue[whisperView] {
	if d.whisper == nil {
		d.whisper = ggui.State(whisperView{})
	}
	return d.whisper
}

// choosingEngine is whether the settings' list of engines is open.
func (d *dictationState) choosingEngine() *ggui.StateValue[bool] {
	if d.engines == nil {
		d.engines = ggui.State(false)
	}
	return d.engines
}

// getWhisper downloads Whisper, once at a time.
func (m *model) getWhisper() {
	state := m.dictation.gettingWhisper()
	if m.post == nil || signal.Peek(state).Getting {
		return
	}
	signal.Set(state, whisperView{Getting: true})
	post := m.post
	stopped, stop := context.WithCancel(context.Background())
	m.dictation.stopWhisper = stop
	offUI(m, 2*time.Hour, func(ctx context.Context) (struct{}, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(stopped, cancel)()
		return struct{}{}, speech.GetWhisper(ctx, func(n int64) {
			post(func() { signal.Set(state, whisperView{Getting: true, Bytes: n}) })
		})
	}, func(_ struct{}, err error) {
		var done whisperView
		switch {
		case err != nil && stopped.Err() != nil:
			m.leaveWhisper()
		case err != nil:
			done.Problem = Tf("Could not download Whisper: %s", err)
		}
		stop()
		m.dictation.stopWhisper = nil
		signal.Set(state, done)
	})
}

func (m *model) chooseEngine(engine string) {
	m.actOnPlugin(&protocol.PluginAction{PluginId: dictationPlugin, Op: protocol.PluginSet, Key: engineSetting, Value: engine})
}

// leaveWhisper has the system's own engine take over where Whisper, which is
// not here, was the one chosen.
func (m *model) leaveWhisper() {
	if m.dictationEngine() == engineWhisper {
		m.chooseEngine(string(engineBuiltIn))
	}
}

// whisperStatus is what the user is told of Whisper, and whether they can
// download it now.
func whisperStatus(v whisperView) (text string, download bool) {
	switch {
	case v.Getting && v.Bytes == 0:
		return T("Getting Whisper ready…"), false
	case v.Getting:
		return Tf("Downloading Whisper… %s of %s", gigabytes(v.Bytes), gigabytes(speech.ModelSize)), false
	case hasWhisper():
		return T("Whisper is downloaded, and runs on this computer."), false
	case v.Problem != "":
		return v.Problem, true
	}
	return Tf("Whisper is a download of %s. It runs on this computer.", gigabytes(speech.ModelSize)), true
}

// deleteWhisper asks before it frees Whisper's space.
func (m *model) deleteWhisper() {
	m.askConfirm(confirmation{
		Title:  T("Delete Whisper?"),
		Body:   Tf("This frees %s. You can download it again.", gigabytes(speech.ModelSize)),
		Action: T("Delete"),
		Run: func() {
			var after whisperView
			if err := speech.DeleteWhisper(); err != nil {
				after.Problem = Tf("Could not delete Whisper: %s", err)
			} else {
				after.Deleted = true
				m.leaveWhisper()
			}
			signal.Set(m.dictation.gettingWhisper(), after)
		},
	})
}

// engineRow is the setting that chooses the engine. Its list also downloads
// Whisper and deletes it, which no Select has room for.
func engineRow(m *model, s *protocol.PluginSetting) ggui.Widget {
	open := m.dictation.choosingEngine()
	return ggui.View(m.dictation.gettingWhisper(), func(v whisperView) ggui.Widget {
		hint := s.GetDescription()
		if v.Getting || v.Problem != "" {
			status, _ := whisperStatus(v)
			hint += "\n" + status
		}
		var options []ggui.Widget
		for _, option := range s.GetOptions() {
			options = append(options, engineOption(m, v, option, option == s.GetValue()))
		}
		face := widget.Row(widget.Expanded(widget.Text(s.GetValue()).NoWrap()), icon("chevron-down").Size(16).Color(skin.Muted)).Align(widget.AlignCenter)
		pop := ui.PopoverWith(face, widget.Column(options...).Stretch()).
			Key(open).Width(pluginFieldWidth).Pad(4).Align(widget.PopupEnd).Name(s.GetLabel()).
			BindOpen(signal.Bind(signal.Getter(open), signal.Setter(open)))
		pop.Trigger().Pad(0, 8, 0, 10)
		return row(s.GetLabel(), hint, widget.Box(pop).Width(pluginFieldWidth).Height(32)) // as high as the fields under it
	})
}

func engineOption(m *model, v whisperView, option string, chosen bool) ggui.Widget {
	whisper := dictationEngine(option) == engineWhisper
	here := whisper && hasWhisper()
	name := option
	parts := []ggui.Widget{widget.Expanded(widget.Text(option).NoWrap())}
	switch {
	case whisper && v.Getting:
		parts = append(parts, muted(widget.Text(fmt.Sprintf("%d%%", v.Bytes*100/speech.ModelSize)).Size(12).NoWrap()))
	case whisper && !here:
		name = T("Download Whisper")
		parts = append(parts, muted(widget.Text(gigabytes(speech.ModelSize)).Size(12).NoWrap()), icon("download").Size(14).Color(skin.Muted))
	}
	if chosen && !(whisper && v.Getting) { // its percentage stands there
		parts = append(parts, icon("check").Size(14))
	}
	pick := ui.ButtonWith(widget.Row(parts...).Gap(6).Align(widget.AlignCenter), func(turn ggui.UI) {
		turn.Set(m.dictation.choosingEngine(), false)
		if !chosen {
			m.chooseEngine(option)
		}
		if whisper && !hasWhisper() {
			m.getWhisper()
		}
	}).Ghost().Pad(6, 8).Radius(6).Name(name)
	var act ggui.Widget
	switch {
	case whisper && v.Getting && v.Bytes > 0: // not before: that would cut Homebrew off halfway
		act = iconButton("x", T("Stop downloading"), func() {
			if stop := m.dictation.stopWhisper; stop != nil {
				stop()
			}
		})
	case here && !v.Getting:
		act = iconButton("trash-2", T("Delete Whisper"), func() {
			signal.Set(m.dictation.choosingEngine(), false)
			m.deleteWhisper()
		})
	default:
		return pick
	}
	return widget.Row(widget.Expanded(pick), act).Align(widget.AlignCenter)
}

// autoModel is the setting's name for leaving the model to speech.Rewrite.
const autoModel = "Auto (Sonnet)"

// modelRow is the setting that chooses the model, from all that the agents
// here have: a plugin's manifest could only list those known when it was
// written.
func modelRow(m *model, s *protocol.PluginSetting) ggui.Widget {
	return ggui.Reactive(func() ggui.Widget {
		names := []string{autoModel}
		values := map[string]string{autoModel: ""}
		chosen := s.GetValue()
		shown := autoModel
		catalogs := signal.Get(m.settings.AgentCatalogs)
		targets := nodeOneShotTargets(signal.Get(m.sessions.Conn), signal.Get(m.sessions.Nodes), "", signal.Get(m.sessions.Agents), false)
		for _, target := range targets {
			name, profile := agentspec.SplitTarget(target)
			if profile != "" {
				continue
			}
			if _, ok := registry.As[agent.OneShot](name); !ok {
				continue
			}
			m.ensureAgentCatalog(name)
			for _, known := range catalogs[name] {
				value := speech.Model{Agent: name, ID: known.GetId()}.String()
				label := cmp.Or(known.GetName(), known.GetId())
				if _, taken := values[label]; taken {
					label += " (" + name + ")"
				}
				names, values[label] = append(names, label), value
				if value == chosen {
					shown = label
				}
			}
		}
		if model := speech.ParseModel(chosen); shown == autoModel && model != (speech.Model{}) {
			shown = model.ID // not listed, or not yet
			names, values[shown] = append(names, shown), chosen
		}
		pick := ui.Combobox(ggui.Bind(func(ggui.Read) string { return shown }, func(_ ggui.UI, name string) {
			shown = name
			m.actOnPlugin(&protocol.PluginAction{PluginId: dictationPlugin, Op: protocol.PluginSet, Key: modelSetting, Value: values[name]})
		})).Options(names).Name(s.GetLabel())
		return row(s.GetLabel(), s.GetDescription(), widget.Box(pick).Width(pluginFieldWidth))
	})
}

// groqKey is the user's key, which the daemon gives to nobody but the plugin:
// the plugin is asked for it.
func (m *model) groqKey(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := m.link.client(ctx)
	if err != nil {
		return "", err
	}
	done, err := c.PluginAction(ctx, &protocol.PluginAction{
		PluginId: dictationPlugin, Op: protocol.PluginRun, Command: groqKeyCommand, Value: dictationPlugin,
	})
	if err != nil {
		return "", err
	}
	if done.GetCopyText() == "" {
		return "", errors.New("the dictation plugin has no Groq key")
	}
	return done.GetCopyText(), nil
}

func (m *model) showDictationSettings() {
	m.showDictation(dictationView{})
	m.openSettings(pluginsSection.id)
	m.settings.show(pluginsSection.id, dictationPlugin)
}
