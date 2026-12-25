package gui

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"

	"github.com/ironpark/mako/internal/app/gui/signal"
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
}

func (d *dictationState) gettingWhisper() *ggui.StateValue[whisperView] {
	if d.whisper == nil {
		d.whisper = ggui.State(whisperView{})
	}
	return d.whisper
}

// getWhisper downloads Whisper, once at a time.
func (m *model) getWhisper() {
	state := m.dictation.gettingWhisper()
	if m.post == nil || signal.Peek(state).Getting {
		return
	}
	signal.Set(state, whisperView{Getting: true})
	post := m.post
	offUI(m, 2*time.Hour, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, speech.GetWhisper(ctx, func(n int64) {
			post(func() { signal.Set(state, whisperView{Getting: true, Bytes: n}) })
		})
	}, func(_ struct{}, err error) {
		var done whisperView
		if err != nil {
			done.Problem = Tf("Could not download Whisper: %s", err)
		}
		signal.Set(state, done)
	})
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

// whisperRow has the dictation plugin's settings download Whisper.
func whisperRow(m *model) ggui.Widget {
	return ggui.View(m.dictation.gettingWhisper(), func(v whisperView) ggui.Widget {
		text, download := whisperStatus(v)
		var control ggui.Widget = widget.EmptyBox()
		if download {
			control = ui.Button(T("Download"), func(ggui.UI) { m.getWhisper() }).Outline().Name(T("Download Whisper"))
		}
		return row(T("Whisper Large V3 Turbo"), text, control)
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
