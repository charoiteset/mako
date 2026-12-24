package gui

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// The fn key dictates in two ways: held, for as long as it is, and pressed
// twice, until it is pressed twice again.

const (
	// fnHoldAfter is how long fn is down when it is held, and not tapped.
	fnHoldAfter = 250 * time.Millisecond
	// fnTapGap is the longest pause between the two presses of a double one.
	fnTapGap = 350 * time.Millisecond
)

type fnAct uint8

const (
	fnNothing fnAct = iota
	fnToggle        // pressed twice
	fnHold          // held from now on
	fnRelease       // and no longer
)

// An fnKey tells what presses of fn mean. Its zero value is the key at rest.
type fnKey struct {
	down   bool
	spent  bool // this press has had its meaning, or is part of a chord
	held   bool
	since  time.Time
	tapped time.Time // when the last tap ended, zero once it cannot be doubled
}

// press takes a press of fn, alone or in a chord with keys already down.
func (k *fnKey) press(at time.Time, alone bool) fnAct {
	if k.down {
		return fnNothing
	}
	twice := alone && !k.tapped.IsZero() && at.Sub(k.tapped) <= fnTapGap
	*k = fnKey{down: true, spent: twice || !alone, since: at}
	if twice {
		return fnToggle
	}
	return fnNothing
}

// wait tells whether fn, still down at at, is held by now.
func (k *fnKey) wait(at time.Time) fnAct {
	if !k.down || k.spent || k.held || at.Sub(k.since) < fnHoldAfter {
		return fnNothing
	}
	k.held = true
	return fnHold
}

func (k *fnKey) release(at time.Time) fnAct {
	was := *k
	*k = fnKey{}
	switch {
	case was.held:
		return fnRelease
	case was.down && !was.spent && at.Sub(was.since) < fnHoldAfter:
		k.tapped = at
	}
	return fnNothing
}

// other takes another key's press: fn with it is a chord, such as fn+delete,
// unless fn is held by then. Words being said are not lost to a stray key.
func (k *fnKey) other() {
	k.tapped = time.Time{}
	k.spent = k.down
}

// dictateByKey does what fn was used for.
func (m *model) dictateByKey(act fnAct) {
	d := &m.dictation
	switch act {
	case fnToggle:
		m.toggleDictation()
	case fnHold:
		if d.run == nil {
			m.toggleDictation()
			d.held = d.run
		}
	case fnRelease:
		run := d.held
		d.held = nil
		if run == nil || d.run != run {
			return
		}
		switch {
		case run.rec == nil && run.done != nil: // finished with the button
		case run.done == nil: // nothing is recorded yet
			m.endDictation(run, "")
		default:
			m.finishDictation(run)
		}
	}
}

// An fnAction is what the system does when fn is pressed: it changes the
// keyboard's language, say. No app is asked first, so the setting itself is
// put off while fn dictates. What it was is in a file until it is put back,
// so that a Mako that crashed does so when it is next started.
type fnAction struct {
	get  func() int32
	set  func(int32)
	path string
}

const fnDoesNothing = 0

func (a fnAction) putOff() error {
	was := a.get()
	if was == fnDoesNothing {
		return nil // the user's own choice, or put off already
	}
	if err := os.WriteFile(a.path, []byte(strconv.Itoa(int(was))), 0o600); err != nil {
		return err
	}
	a.set(fnDoesNothing)
	return nil
}

func (a fnAction) putBack() error {
	text, err := os.ReadFile(a.path)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	// One chosen since is left as it is.
	if was, err := strconv.ParseInt(strings.TrimSpace(string(text)), 10, 32); err == nil && a.get() == fnDoesNothing {
		a.set(int32(was))
	}
	return os.Remove(a.path)
}
