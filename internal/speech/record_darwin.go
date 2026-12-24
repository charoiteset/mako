//go:build darwin && !ios

package speech

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Supported reports whether this system's microphone can be recorded.
const Supported = true

// maxSeconds is the longest recording made.
const maxSeconds = 600.0

var loadAVFoundation = sync.OnceValue(func() error {
	_, err := purego.Dlopen("/System/Library/Frameworks/AVFoundation.framework/AVFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	return err
})

// pooled runs fn with an autorelease pool, on one thread as a pool needs.
func pooled(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	fn()
}

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

// Allowed reports whether the user lets this app use the microphone, asking
// them the first time.
func Allowed(ctx context.Context) (bool, error) {
	if err := loadAVFoundation(); err != nil {
		return false, err
	}
	const (
		undetermined = 0
		authorized   = 3
	)
	answer := make(chan bool, 1)
	pooled(func() {
		device, audio := objc.ID(objc.GetClass("AVCaptureDevice")), nsString("soun")
		switch objc.Send[int](device, objc.RegisterName("authorizationStatusForMediaType:"), audio) {
		case authorized:
			answer <- true
		case undetermined:
			block := objc.NewBlock(func(_ objc.Block, ok bool) { answer <- ok })
			defer block.Release() // AVFoundation keeps its own copy
			device.Send(objc.RegisterName("requestAccessForMediaType:completionHandler:"), audio, block)
		default:
			answer <- false
		}
	})
	select {
	case ok := <-answer:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// A Recording is the microphone being recorded to a file.
type Recording struct {
	recorder objc.ID
	level    atomic.Uint64 // the bits of a float64
	done     chan struct{}
	metered  sync.WaitGroup
}

// Record records the microphone to a WAV file at path until Stop.
func Record(path string) (*Recording, error) {
	if err := loadAVFoundation(); err != nil {
		return nil, err
	}
	var r *Recording
	pooled(func() {
		number := objc.ID(objc.GetClass("NSNumber"))
		integer := func(v int) objc.ID { return number.Send(objc.RegisterName("numberWithInteger:"), v) }
		settings := objc.ID(objc.GetClass("NSMutableDictionary")).Send(objc.RegisterName("dictionary"))
		for key, value := range map[string]objc.ID{
			"AVFormatIDKey":             integer('l'<<24 | 'p'<<16 | 'c'<<8 | 'm'),
			"AVSampleRateKey":           integer(sampleRate),
			"AVNumberOfChannelsKey":     integer(1),
			"AVLinearPCMBitDepthKey":    integer(16),
			"AVLinearPCMIsFloatKey":     integer(0),
			"AVLinearPCMIsBigEndianKey": integer(0),
		} {
			settings.Send(objc.RegisterName("setObject:forKey:"), value, nsString(key))
		}
		url := objc.ID(objc.GetClass("NSURL")).Send(objc.RegisterName("fileURLWithPath:"), nsString(path))
		recorder := objc.ID(objc.GetClass("AVAudioRecorder")).Send(objc.RegisterName("alloc")).
			Send(objc.RegisterName("initWithURL:settings:error:"), url, settings, uintptr(0))
		if recorder == 0 {
			return
		}
		recorder.Send(objc.RegisterName("setMeteringEnabled:"), true)
		if !objc.Send[bool](recorder, objc.RegisterName("recordForDuration:"), maxSeconds) {
			recorder.Send(objc.RegisterName("release"))
			return
		}
		r = &Recording{recorder: recorder, done: make(chan struct{})}
	})
	if r == nil {
		return nil, errors.New("the microphone could not be started")
	}
	r.metered.Go(r.meter)
	return r, nil
}

// Level is how loud the microphone is now, from 0, a quiet room, to 1. It
// takes no time, so it can be asked for while painting.
func (r *Recording) Level() float64 { return math.Float64frombits(r.level.Load()) }

// meter keeps the level until Stop.
func (r *Recording) meter() {
	tick := time.NewTicker(time.Second / 40)
	defer tick.Stop()
	for {
		select {
		case <-r.done:
			return
		case <-tick.C:
			pooled(func() { r.level.Store(math.Float64bits(r.measure())) })
		}
	}
}

func (r *Recording) measure() float64 {
	const floor, ceiling = -50.0, -24.0 // decibels: a quiet room, and speech at a desk
	r.recorder.Send(objc.RegisterName("updateMeters"))
	db := float64(objc.Send[float32](r.recorder, objc.RegisterName("averagePowerForChannel:"), 0))
	return min(max((db-floor)/(ceiling-floor), 0), 1)
}

// Stop ends the recording and completes its file. It is called once.
func (r *Recording) Stop() {
	close(r.done)
	r.metered.Wait()
	pooled(func() {
		r.recorder.Send(objc.RegisterName("stop"))
		r.recorder.Send(objc.RegisterName("release"))
	})
}
