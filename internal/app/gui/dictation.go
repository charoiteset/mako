package gui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ironpark/ggui"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/speech"
	"github.com/ironpark/mako/internal/wire/config"
	"github.com/ironpark/mako/internal/wire/protocol"
)

// Dictation: what is said to this machine's microphone, written into a
// session's draft and never sent by itself. One session is dictated to at a
// time, wherever it runs.

type dictationPhase uint8

const (
	dictationIdle dictationPhase = iota
	dictationNoWhisper
	dictationStarting
	dictationListening
	dictationTranscribing
	dictationRewriting
	dictationSwapping // the words fade out, for others to take their place
)

// busy is a phase that has the microphone or its words.
func (p dictationPhase) busy() bool { return p >= dictationStarting }

// barred is a phase that has the composer's bar for its own.
func (p dictationPhase) barred() bool { return p >= dictationStarting && p <= dictationTranscribing }

// dictationView is what the composer of Session shows of it.
type dictationView struct {
	Session string
	Phase   dictationPhase
	Seconds int
	Note    string
	Setup   bool // Note is of something the plugin's settings can change
}

// dictationState is on the UI goroutine only. The zero value is idle.
type dictationState struct {
	view *ggui.StateValue[dictationView]
	// whisper is how getting Whisper goes.
	whisper *ggui.StateValue[whisperView]
	// stopWhisper cuts its download off, nil while there is none.
	stopWhisper context.CancelFunc
	// engines is whether the settings' list of engines is open.
	engines *ggui.StateValue[bool]
	run     *dictationRun
	// held is the run that lasts while fn is held, nil without one.
	held *dictationRun
	// voice is the motion of the line that shows it.
	voice voiceMotion
	// rewritten is the last dictation, to be put back as it was said or
	// written again. Its said and written are the same as spoken.
	rewritten rewrittenDictation
	// signing is the box, by its session or tab, that asks for the user's
	// signature.
	signing *ggui.StateValue[string]
}

type rewrittenDictation struct{ session, said, written string }

func (d *dictationState) signs() *ggui.StateValue[string] {
	if d.signing == nil {
		d.signing = ggui.State("")
	}
	return d.signing
}

func (d *dictationState) shown() *ggui.StateValue[dictationView] {
	if d.view == nil {
		d.view = ggui.State(dictationView{})
	}
	return d.view
}

// A dictationBox is a message box that takes dictation: a session's, or that
// of a new session's tab, which has no conversation yet.
type dictationBox struct {
	draft ggui.Binding[string]
	open  func() bool // whether it is still there to take words
	root  fileRoot
	talk  func() []*protocol.ChatMessage
}

func (m *model) dictationBox(id string) dictationBox {
	if isLaunchTab(id) {
		l := m.launchOf(id)
		form := signal.Peek(l.Form)
		return dictationBox{
			draft: l.Form.Field(func(f *newSession) *string { return &f.Prompt }),
			open:  func() bool { return m.sessions.peekLaunch(id) == l && !signal.Peek(l.Starting) },
			root:  fileRoot{Node: form.NodeID, Path: form.Project},
			talk:  func() []*protocol.ChatMessage { return nil },
		}
	}
	state := m.chatState(id)
	box := dictationBox{
		draft: state.draft,
		open:  func() bool { return m.sessions.isCurrentChat(id, state) },
		talk:  func() []*protocol.ChatMessage { return signal.Peek(state.result).Chat.GetMessages() },
	}
	if s, ok := m.session(id); ok {
		box.root = fileRoot{Node: s.GetNodeId(), Path: m.sessionRoot(s)}
	}
	return box
}

// A dictationRun is one press of the button to the words it makes. What
// ends later than the run finds it is not the current one, and stops.
type dictationRun struct {
	id     string
	box    dictationBox
	ctx    context.Context
	cancel context.CancelFunc
	dir    string
	rec    *speech.Recording
	engine speech.Engine
	spare  speech.Engine // hears what engine could not, nil without one
	files  []string
	note   string // what the user is told when it ends well
	// spoken gives the language once told, "" if it was not; done says the
	// talking is over.
	spoken chan string
	done   context.CancelFunc
}

func (r *dictationRun) wav() string { return filepath.Join(r.dir, "speech.wav") }

// close stops r, and returns what frees the rest it holds, which takes a
// moment.
func (r *dictationRun) close() (free func()) {
	r.cancel()
	if r.rec != nil {
		r.rec.Stop()
		r.rec = nil
	}
	return func() {
		if r.engine != nil {
			r.engine.Close()
		}
		os.RemoveAll(r.dir)
	}
}

func dictationStyle(p prefs) speech.Style {
	if s := speech.Style(p.DictationStyle); s.Valid() {
		return s
	}
	return speech.AsSpoken
}

// dictationPlugin is the user's plugin that dictation belongs to: there is a
// microphone while it is on, and its prompts/ say what a style does.
const dictationPlugin = "dictation"

// dictates reports whether there is dictation here.
func (m *model) dictates() ggui.Readable[bool] {
	return ggui.Distinct(ggui.Map(m.plugins.List, func(list []*protocol.PluginInfo) bool {
		return speech.Supported && slices.ContainsFunc(list, func(p *protocol.PluginInfo) bool {
			return p.GetId() == dictationPlugin && (p.GetState() == protocol.PluginReady || p.GetState() == protocol.PluginRunning)
		})
	}), func(a, b bool) bool { return a == b })
}

// dictationInstructions are what style does to the words, "" when it leaves
// them: the user's own for their signature, or else the plugin's prompt, read
// anew so that an edit to it is used at once.
func dictationInstructions(p prefs, style speech.Style) (string, error) {
	if own := strings.TrimSpace(p.DictationSignature); style == speech.Signature && own != "" {
		return own, nil
	}
	if !style.Rewrites() {
		return "", nil
	}
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	text, err := os.ReadFile(filepath.Join(dir, "plugins", dictationPlugin, "prompts", string(style)+".md"))
	if err != nil {
		return "", err
	}
	prompt := strings.TrimSpace(string(text))
	if prompt == "" {
		return "", fmt.Errorf("%s.md is empty", style)
	}
	return prompt, nil
}

// toggleDictation is the shortcut's: it finishes the dictation under way, or
// starts one in the chat or the new session's tab that has the focus.
func (m *model) toggleDictation() {
	id := m.layout.peekActiveTab()
	if !isLaunchTab(id) {
		id = m.chatTarget()
	}
	if m.dictation.run != nil {
		id = m.dictation.run.id
	}
	if id != "" && (m.dictation.run != nil || signal.Peek(m.dictates())) {
		m.dictate(id)
	}
}

// dictate starts dictating to session id, or finishes it.
func (m *model) dictate(id string) {
	view := signal.Peek(m.dictation.shown())
	switch {
	case view.Phase == dictationListening:
		if view.Session == id {
			m.finishDictation(m.dictation.run)
		}
	case view.Phase.busy():
	default:
		engine := m.dictationEngine()
		if lacks, ok := engine.lacks(m); ok {
			lacks.Session = id
			m.showDictation(lacks)
			return
		}
		m.startDictation(id, engine)
	}
}

func (m *model) showDictation(v dictationView) { signal.Set(m.dictation.shown(), v) }

func (m *model) startDictation(id string, engine dictationEngine) {
	dir, err := os.MkdirTemp("", "mako-dictation-*")
	if err != nil {
		m.showDictation(dictationView{Session: id, Note: err.Error()})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &dictationRun{id: id, box: m.dictationBox(id), ctx: ctx, cancel: cancel, dir: dir}
	m.dictation.run, m.dictation.voice = run, voiceMotion{}
	m.showDictation(dictationView{Session: id, Phase: dictationStarting})
	if run.box.root.Path != "" {
		m.listProjectFiles(run.box.root, func(r *protocol.SearchResult, _ error) {
			run.files = r.GetFiles() // none is only fewer names to hear by
		})
	}
	offUI(m, 2*time.Minute, func(ctx context.Context) (*speech.Recording, error) {
		ok, err := speech.Allowed(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New(T("Mako may not use the microphone. Allow it in System Settings ▸ Privacy & Security ▸ Microphone."))
		}
		return speech.Record(run.wav())
	}, func(rec *speech.Recording, err error) {
		if m.dictation.run != run {
			if rec != nil {
				rec.Stop()
			}
			return
		}
		run.rec = rec
		if err == nil {
			run.engine, err = engine.start(m)
			run.spare = engine.spare()
		}
		if err != nil {
			m.endDictation(run, err.Error())
			return
		}
		talking, done := context.WithCancel(run.ctx)
		run.done, run.spoken = done, make(chan string, 1)
		go run.tellLanguage(talking, run.engine)
		m.showDictation(dictationView{Session: id, Phase: dictationListening})
		m.countDictation(run, time.Now())
	})
}

// languageAfter is how long the user has talked when the language is told.
// Telling it takes the time that knowing it saves, so a user done just after
// waits no longer than one whose language was not asked.
const languageAfter = 3 * time.Second

// tellLanguage tells the language while the user still talks, unless they
// are done sooner.
func (r *dictationRun) tellLanguage(talking context.Context, engine speech.Engine) {
	select {
	case <-talking.Done():
		r.spoken <- ""
	case <-time.After(languageAfter):
		language, err := engine.Language(r.ctx, r.wav())
		if err != nil {
			language = "" // told with the words, as it is when they are few
		}
		r.spoken <- language
	}
}

// countDictation keeps the seconds shown while run listens, for as long as
// its box is there: a new session's goes as the session starts.
func (m *model) countDictation(run *dictationRun, since time.Time) {
	time.AfterFunc(time.Second, func() {
		m.post(func() {
			if m.dictation.run != run || run.rec == nil {
				return
			}
			if !run.box.open() {
				m.endDictation(run, "")
				return
			}
			signal.Update(m.dictation.shown(), func(v dictationView) dictationView {
				v.Seconds = int(time.Since(since).Seconds())
				return v
			})
			m.countDictation(run, since)
		})
	})
}

// endDictation gives up run's hold on the microphone, saying note, or run's
// own, if any.
func (m *model) endDictation(run *dictationRun, note string) {
	if m.dictation.run != run {
		return
	}
	m.dictation.run = nil
	go run.close()()
	m.showDictation(dictationView{Session: run.id, Note: cmp.Or(note, run.note)})
}

func (m *model) cancelDictation() {
	if run := m.dictation.run; run != nil {
		m.endDictation(run, "")
	}
}

// quitDictation leaves no engine behind as the app quits.
func (m *model) quitDictation() {
	if run := m.dictation.run; run != nil {
		run.close()()
	}
}

func (m *model) finishDictation(run *dictationRun) {
	run.rec.Stop()
	run.rec = nil
	run.done()
	signal.Update(m.dictation.shown(), func(v dictationView) dictationView { v.Phase = dictationTranscribing; return v })
	names := dictationNames(run.box.root.Path, run.files, run.box.talk())
	engine, spare := run.engine, run.spare
	type heard struct{ said, note string }
	offUI(m, 5*time.Minute, func(ctx context.Context) (heard, error) {
		defer engine.Close() // a rewrite does not need its memory
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(run.ctx, cancel)()
		silent, err := speech.Silent(run.wav())
		if err != nil || silent {
			return heard{}, err
		}
		language, names := <-run.spoken, clipNames(names, maxHeardNames)
		said, err := engine.Transcribe(ctx, run.wav(), language, names)
		if err != nil && spare != nil && ctx.Err() == nil {
			if again, spareErr := spare.Transcribe(ctx, run.wav(), language, names); spareErr == nil {
				return heard{again, Tf("Groq did not answer, so the built-in engine wrote this: %s", err)}, nil
			}
		}
		return heard{said: said}, err
	}, func(h heard, err error) {
		said := h.said
		run.note = h.note
		switch {
		case m.dictation.run != run:
		case err != nil:
			m.endDictation(run, Tf("Could not transcribe: %s", err))
		case said == "":
			m.endDictation(run, T("No speech was heard."))
		default:
			m.fadeDraft(run, func(draft string) (string, bool) { return withDictated(draft, said), true }, func() {
				m.styleDictation(run, said)
			})
		}
	})
}

// styleDictation puts the style chosen by now on what was said, which the
// draft holds.
func (m *model) styleDictation(run *dictationRun, said string) {
	m.dictation.rewritten = rewrittenDictation{session: run.id, said: said, written: said}
	p := signal.Peek(m.Prefs)
	instructions, err := dictationInstructions(p, dictationStyle(p))
	switch {
	case err != nil:
		m.endDictation(run, Tf("Could not rewrite it, so this is what you said: %s", err))
	case instructions != "":
		m.rewriteDictation(run, instructions, said)
	default:
		m.endDictation(run, "")
	}
}

// redictate writes the last dictation again in the style chosen, from what
// was said and not from what another style made of it. Without one in box
// id's draft it does nothing.
func (m *model) redictate(id string) {
	if !m.redictates(id) {
		return
	}
	box, said := m.dictationBox(id), m.dictation.rewritten.said
	ctx, cancel := context.WithCancel(context.Background())
	run := &dictationRun{id: id, box: box, ctx: ctx, cancel: cancel}
	m.dictation.run = run
	draft := signal.Peek(box.draft)
	if before, _ := m.asSaid(id, draft); before == draft {
		m.styleDictation(run, said)
		return
	}
	m.fadeDraft(run, func(draft string) (string, bool) { return m.asSaid(id, draft) }, func() {
		m.styleDictation(run, said)
	})
}

// redictates reports whether box id has a dictation to write again.
func (m *model) redictates(id string) bool {
	if signal.Peek(m.dictation.shown()).Phase.busy() || m.dictation.rewritten.session != id {
		return false
	}
	box := m.dictationBox(id)
	_, ok := m.asSaid(id, signal.Peek(box.draft))
	return ok && box.open()
}

// rewriteDictation has what was said, in the draft by now, rewritten as
// instructions say.
func (m *model) rewriteDictation(run *dictationRun, instructions, said string) {
	m.showDictation(dictationView{Session: run.id, Phase: dictationRewriting})
	agents, model := m.cfg.Agents, m.dictationModel()
	offUI(m, 45*time.Second, func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(run.ctx, cancel)()
		return speech.Rewrite(ctx, agents, model, instructions, said)
	}, func(written string, err error) {
		switch {
		case m.dictation.run != run:
		case err != nil:
			m.endDictation(run, Tf("Could not rewrite it, so this is what you said: %s", err))
		default:
			m.fadeDraft(run, func(draft string) (string, bool) { return replaceLast(draft, said, written) }, func() {
				m.dictation.rewritten = rewrittenDictation{session: run.id, said: said, written: written}
				m.endDictation(run, "")
			})
		}
	})
}

// fadeDraft fades the draft out, and what change makes of it in. A draft
// sent or edited meanwhile, which change does not take, is left as it is.
func (m *model) fadeDraft(run *dictationRun, change func(draft string) (string, bool), then func()) {
	if !run.box.open() {
		m.endDictation(run, "")
		return
	}
	m.showDictation(dictationView{Session: run.id, Phase: dictationSwapping})
	time.AfterFunc(motionDuration, func() {
		m.post(func() {
			if m.dictation.run != run {
				return
			}
			next, ok := "", false
			if run.box.open() {
				next, ok = change(signal.Peek(run.box.draft))
			}
			if !ok {
				m.endDictation(run, "")
				return
			}
			signal.Set(run.box.draft, next)
			then()
		})
	})
}

// replaceLast is s with the last old in it made new, false without one.
func replaceLast(s, old, new string) (string, bool) {
	at := strings.LastIndex(s, old)
	if at < 0 || old == "" {
		return s, false
	}
	return s[:at] + new + s[at+len(old):], true
}

// withDictated is draft with text after it, a space between.
func withDictated(draft, text string) string {
	if last, _ := utf8.DecodeLastRuneInString(draft); draft != "" && !unicode.IsSpace(last) {
		draft += " "
	}
	return draft + text
}

// unrewritten is session id's draft with the last dictation as it was said,
// while the draft still holds what a style made of it.
func (m *model) unrewritten(id, draft string) (string, bool) {
	last := m.dictation.rewritten
	if last.session != id || last.said == last.written {
		return "", false
	}
	return replaceLast(draft, last.written, last.said)
}

// asSaid is box id's draft with the last dictation as it was said, for a
// style to be put on it, false when there is none to write again.
func (m *model) asSaid(id, draft string) (string, bool) {
	last := m.dictation.rewritten
	if last.session != id || last.said == "" || draft == "" {
		return "", false
	}
	// Words edited since are left alone: they may be another message.
	return replaceLast(draft, last.written, last.said)
}

// maxHeardNames is how many bytes of names Whisper is given, which reads
// only some 200 tokens. A rewrite is given none: it put file names where
// people said ordinary words.
const maxHeardNames = 500

// dictationNames are the names likely to be said in project: its own, then
// its files', those the conversation speaks of first.
func dictationNames(project string, files []string, messages []*protocol.ChatMessage) []string {
	var talk strings.Builder
	for _, msg := range messages[max(0, len(messages)-40):] {
		talk.WriteString(msg.GetText())
		talk.WriteByte('\n')
	}
	said := talk.String()
	names := []string{"Mako", "Claude Code", "Codex"}
	if project != "" {
		names = append(names, baseName(project))
	}
	var others []string
	seen := map[string]bool{}
	for _, f := range files {
		name := baseName(f)
		if seen[name] {
			continue
		}
		seen[name] = true
		if strings.Contains(said, name) {
			names = append(names, name)
		} else {
			others = append(others, name)
		}
	}
	return append(names, others...)
}

// clipNames is as many of names, from the first, as take up limit bytes.
func clipNames(names []string, limit int) []string {
	for i, name := range names {
		if limit -= len(name) + len(", "); limit < 0 {
			return slices.Clip(names[:i])
		}
	}
	return names
}
