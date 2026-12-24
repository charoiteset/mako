//go:build darwin && !ios

package gui

import (
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggwd"

	"github.com/ironpark/mako/internal/app/gui/signal"
	"github.com/ironpark/mako/internal/wire/config"
)

// watchDictationKey has fn dictate while Mako is in front, for as long as the
// app runs. AppKit tells of fn only as a change of modifiers, which ggui does
// not pass on, so its events are watched, on its thread.
func watchDictationKey(m *model) func() {
	const (
		keyDown      = 10
		flagsChanged = 12
		mask         = uint64(1)<<keyDown | uint64(1)<<flagsChanged

		fnCode    = 63
		globeCode = 179 // what the same key sends besides, as the globe

		fnFlag     = uint(1) << 23
		otherFlags = uint(0b1111) << 17 // shift, control, option and command
		poll       = 50 * time.Millisecond
	)
	nsEvent := objc.ID(objc.GetClass("NSEvent"))
	var token objc.ID
	var key fnKey // on AppKit's thread only
	do := func(act fnAct) {
		if act != fnNothing {
			m.post(func() { m.dictateByKey(act) })
		}
	}
	// follow looks after a press until it is over. Its end is asked for, as
	// no event tells of it once another app is in front.
	var follow func()
	follow = func() {
		ggwd.RunOnMainThread(func() {
			if !key.down {
				return
			}
			if objc.Send[uint](nsEvent, objc.RegisterName("modifierFlags"))&fnFlag == 0 {
				do(key.release(time.Now()))
				return
			}
			do(key.wait(time.Now()))
			time.AfterFunc(poll, follow)
		})
	}
	ggwd.RunOnMainThread(func() {
		handler := objc.NewBlock(func(_ objc.Block, event objc.ID) objc.ID {
			now := time.Now()
			code := objc.Send[uint16](event, objc.RegisterName("keyCode"))
			flags := objc.Send[uint](event, objc.RegisterName("modifierFlags"))
			switch changed := objc.Send[uint](event, objc.RegisterName("type")) == flagsChanged; {
			case changed && code == fnCode && flags&fnFlag == 0:
				do(key.release(now))
			case changed && code == fnCode:
				if key.down {
					break
				}
				do(key.press(now, flags&otherFlags == 0))
				time.AfterFunc(fnHoldAfter, follow)
			case code != globeCode:
				key.other()
			}
			return event
		})
		defer handler.Release()
		token = nsEvent.Send(objc.RegisterName("addLocalMonitorForEventsMatchingMask:handler:"), mask, handler)
	})
	return func() {
		if token != 0 {
			ggwd.RunOnMainThread(func() { nsEvent.Send(objc.RegisterName("removeMonitor:"), token) })
		}
	}
}

// systemFnAction is this Mac's, false where it cannot be changed. The calls
// are those System Settings makes, which take effect at once, and are made
// on the main thread.
var systemFnAction = sync.OnceValues(func() (fnAction, bool) {
	dir, err := config.Dir()
	if err != nil {
		return fnAction{}, false
	}
	carbon, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fnAction{}, false
	}
	get, err := purego.Dlsym(carbon, "TISGetFnUsageType")
	if err != nil {
		return fnAction{}, false
	}
	set, err := purego.Dlsym(carbon, "TISUpdateFnUsageType")
	if err != nil {
		return fnAction{}, false
	}
	a := fnAction{path: filepath.Join(dir, "fn-action")}
	purego.RegisterFunc(&a.get, get)
	purego.RegisterFunc(&a.set, set)
	return a, true
})

// putBackFnAction leaves fn to the system again, on the main thread.
func putBackFnAction() {
	if a, ok := systemFnAction(); ok {
		if err := a.putBack(); err != nil {
			log.Printf("mako: fn key: %v", err)
		}
	}
}

// ownFnKey keeps the system from acting on fn while Mako is in front and
// dictates, and only then: in other apps fn does what the user chose.
func ownFnKey(m *model) func() {
	var wanted atomic.Bool
	app := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	follow := func() {
		if !wanted.Load() || !objc.Send[bool](app, objc.RegisterName("isActive")) {
			putBackFnAction()
			return
		}
		if a, ok := systemFnAction(); ok {
			if err := a.putOff(); err != nil {
				log.Printf("mako: fn key: %v", err)
			}
		}
	}
	center := objc.ID(objc.GetClass("NSNotificationCenter")).Send(objc.RegisterName("defaultCenter"))
	var observers []objc.ID
	ggwd.RunOnMainThread(func() {
		changed := objc.NewBlock(func(objc.Block, objc.ID) { follow() })
		defer changed.Release()
		for _, name := range []string{"NSApplicationDidBecomeActiveNotification", "NSApplicationDidResignActiveNotification"} {
			observer := center.Send(objc.RegisterName("addObserverForName:object:queue:usingBlock:"), nsString(name), objc.ID(0), objc.ID(0), changed)
			observers = append(observers, observer.Send(objc.RegisterName("retain")))
		}
	})
	signal.Effect(func(read ggui.Read) ggui.Cleanup {
		wanted.Store(read.Get(m.dictates()))
		ggwd.RunOnMainThread(follow)
		return nil
	})
	return func() {
		ggwd.RunOnMainThread(func() {
			for _, observer := range observers {
				center.Send(objc.RegisterName("removeObserver:"), observer)
				observer.Send(objc.RegisterName("release"))
			}
		})
	}
}
