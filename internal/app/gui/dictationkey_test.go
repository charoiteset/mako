package gui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ironpark/mako/internal/app/gui/signal"
)

// playFn plays steps to a key: a letter, and the milliseconds since the last.
func playFn(steps ...any) (acts []fnAct) {
	var k fnKey
	at := time.Unix(1000, 0)
	for i := 0; i < len(steps); i += 2 {
		at = at.Add(time.Duration(steps[i+1].(int)) * time.Millisecond)
		var act fnAct
		switch steps[i] {
		case "down":
			act = k.press(at, true)
		case "chord":
			act = k.press(at, false)
		case "wait":
			act = k.wait(at)
		case "up":
			act = k.release(at)
		case "other":
			k.other()
		}
		if act != fnNothing {
			acts = append(acts, act)
		}
	}
	return acts
}

func TestWhatFnMeans(t *testing.T) {
	for name, tc := range map[string]struct {
		steps []any
		want  []fnAct
	}{
		"a tap":                   {[]any{"down", 0, "up", 80, "wait", 170}, nil},
		"a double press":          {[]any{"down", 0, "up", 80, "down", 120, "wait", 250, "up", 10}, []fnAct{fnToggle}},
		"two double presses":      {[]any{"down", 0, "up", 80, "down", 120, "up", 80, "down", 2000, "up", 80, "down", 120, "up", 80}, []fnAct{fnToggle, fnToggle}},
		"three presses":           {[]any{"down", 0, "up", 80, "down", 100, "up", 80, "down", 100, "up", 80}, []fnAct{fnToggle}},
		"two taps apart":          {[]any{"down", 0, "up", 80, "down", 600, "up", 80}, nil},
		"a hold":                  {[]any{"down", 0, "wait", 250, "wait", 50, "up", 3000}, []fnAct{fnHold, fnRelease}},
		"a tap after a hold":      {[]any{"down", 0, "wait", 250, "up", 500, "down", 100, "up", 80}, []fnAct{fnHold, fnRelease}},
		"a stray key in a hold":   {[]any{"down", 0, "wait", 250, "other", 500, "wait", 50, "up", 500}, []fnAct{fnHold, fnRelease}},
		"fn+delete":               {[]any{"down", 0, "other", 100, "wait", 150, "up", 100}, nil},
		"fn+delete twice":         {[]any{"down", 0, "other", 50, "up", 50, "down", 100, "other", 50, "up", 50}, nil},
		"a key between two taps":  {[]any{"down", 0, "up", 80, "other", 50, "down", 50, "up", 80}, nil},
		"command held before fn":  {[]any{"chord", 0, "wait", 300, "up", 100}, nil},
		"command on second press": {[]any{"down", 0, "up", 80, "chord", 100, "up", 80}, nil},
	} {
		if got := playFn(tc.steps...); !slices.Equal(got, tc.want) {
			t.Errorf("%s does %v, want %v", name, got, tc.want)
		}
	}
}

// Whatever is pressed, a hold that began ends, once, before anything else
// happens, and always by the time fn is up.
func FuzzEveryHoldEnds(f *testing.F) {
	f.Add([]byte{0, 10, 2, 60, 1, 10})
	f.Add([]byte{0, 10, 2, 60, 3, 10, 2, 60, 1, 1, 0, 1})
	f.Fuzz(func(t *testing.T, in []byte) {
		var k fnKey
		at, holding := time.Unix(1000, 0), false
		take := func(act fnAct) {
			switch act {
			case fnHold, fnToggle:
				if holding {
					t.Fatalf("%v during a hold", act)
				}
				holding = act == fnHold
			case fnRelease:
				if !holding {
					t.Fatalf("%v without a hold", act)
				}
				holding = false
			}
		}
		for ; len(in) > 1; in = in[2:] {
			at = at.Add(time.Duration(in[1]) * 5 * time.Millisecond)
			switch in[0] % 5 {
			case 0:
				take(k.press(at, true))
			case 1:
				take(k.release(at))
				if holding {
					t.Fatal("fn is up and still held")
				}
			case 2:
				take(k.wait(at))
			case 3:
				k.other()
			case 4:
				take(k.press(at, false))
			}
		}
	})
}

func TestFnLeavesADictationItDidNotHold(t *testing.T) {
	m, _ := dictationProbe(t)
	start := func() *dictationRun {
		run := &dictationRun{id: "s", box: m.dictationBox("s"), cancel: func() {}, dir: t.TempDir()}
		m.dictation.run = run
		m.showDictation(dictationView{Session: "s", Phase: dictationStarting})
		return run
	}
	run := start()
	m.dictateByKey(fnHold)
	m.dictateByKey(fnRelease)
	if m.dictation.run != run {
		t.Fatal("holding fn ended a dictation begun otherwise")
	}
	m.dictation.held = run
	m.dictateByKey(fnRelease)
	if m.dictation.run != nil || signal.Peek(m.dictation.shown()).Phase != dictationIdle {
		t.Fatal("fn let go before the microphone was on left it to come on")
	}

	stale := run
	run = start()
	m.dictation.held = stale
	m.dictateByKey(fnRelease)
	if m.dictation.run != run {
		t.Fatal("letting go of fn ended a later dictation")
	}

	// Finished with the button while fn was still down.
	run.done = func() {}
	m.dictation.held = run
	m.dictateByKey(fnRelease)
	if m.dictation.run != run {
		t.Fatal("letting go of fn threw away words being transcribed")
	}
}

func TestTheSystemsFnActionIsPutBack(t *testing.T) {
	now := int32(1)
	a := fnAction{get: func() int32 { return now }, set: func(v int32) { now = v }, path: filepath.Join(t.TempDir(), "fn-action")}
	step := func(what string, do func() error, want int32) {
		t.Helper()
		if err := do(); err != nil || now != want {
			t.Fatalf("%s: the action is %d, want %d (%v)", what, now, want, err)
		}
	}
	step("nothing to put back", a.putBack, 1)
	step("put off", a.putOff, 0)
	step("put off again, as after a crash", a.putOff, 0)
	step("put back", a.putBack, 1)
	if _, err := os.Stat(a.path); !os.IsNotExist(err) {
		t.Error("the file outlives its use")
	}
	step("put off", a.putOff, 0)
	now = 2
	step("put back over one chosen since", a.putBack, 2)
	now = 0
	step("the user's own nothing, put off", a.putOff, 0)
	step("and put back", a.putBack, 0)

	a.path = filepath.Join(t.TempDir(), "gone", "fn-action")
	now = 1
	if a.putOff() == nil || now != 1 {
		t.Error("put off without a way back")
	}
}
