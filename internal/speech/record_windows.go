package speech

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Supported reports whether this system's microphone can be recorded.
const Supported = true

// maxSeconds is the longest recording made.
const maxSeconds = 600

var (
	winmm                 = windows.NewLazySystemDLL("winmm.dll")
	waveInOpen            = winmm.NewProc("waveInOpen")
	waveInPrepareHeader   = winmm.NewProc("waveInPrepareHeader")
	waveInUnprepareHeader = winmm.NewProc("waveInUnprepareHeader")
	waveInAddBuffer       = winmm.NewProc("waveInAddBuffer")
	waveInStart           = winmm.NewProc("waveInStart")
	waveInReset           = winmm.NewProc("waveInReset")
	waveInClose           = winmm.NewProc("waveInClose")
)

// waveFormat is WAVEFORMATEX.
type waveFormat struct {
	tag, channels     uint16
	rate, bytesPerSec uint32
	align, bits, more uint16
}

// waveHeader is WAVEHDR.
type waveHeader struct {
	data          uintptr
	length, taken uint32
	user          uintptr
	flags, loops  uint32
	next, unused  uintptr
}

const (
	waveMapper = math.MaxUint32 // the user's default microphone
	bufferDone = 1              // WHDR_DONE
)

// Allowed is true: Windows asks nothing of a desktop app, and gives silence
// when its privacy settings keep the microphone from them.
func Allowed(context.Context) (bool, error) { return true, nil }

// A Recording is the microphone being recorded to a file.
type Recording struct {
	file    *os.File
	device  uintptr
	headers [8]waveHeader // filled in turn, a twentieth of a second each
	sound   [8][sampleRate / 20 * 2]byte
	pin     runtime.Pinner
	size    uint32
	level   atomic.Uint64 // the bits of a float64
	done    chan struct{}
	written sync.WaitGroup
}

func waveCall(proc *windows.LazyProc, args ...uintptr) error {
	if code, _, _ := proc.Call(args...); code != 0 {
		return fmt.Errorf("the microphone could not be recorded: %s %d", proc.Name, code)
	}
	return nil
}

// Record records the microphone to a WAV file at path until Stop.
func Record(path string) (*Recording, error) {
	if err := winmm.Load(); err != nil {
		return nil, err
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	r := &Recording{file: file, done: make(chan struct{})}
	r.pin.Pin(r) // Windows writes to its headers and sound
	if err := r.start(); err != nil {
		if r.device != 0 {
			r.release()
		}
		r.pin.Unpin()
		return nil, errors.Join(err, file.Close())
	}
	r.written.Go(r.write)
	return r, nil
}

func (r *Recording) start() error {
	if _, err := r.file.Write(wavHeader(0)); err != nil {
		return err
	}
	format := waveFormat{tag: 1, channels: 1, rate: sampleRate, bytesPerSec: sampleRate * 2, align: 2, bits: 16}
	if err := waveCall(waveInOpen, uintptr(unsafe.Pointer(&r.device)), waveMapper, uintptr(unsafe.Pointer(&format)), 0, 0, 0); err != nil {
		return err
	}
	for i := range r.headers {
		h := &r.headers[i]
		h.data, h.length = uintptr(unsafe.Pointer(&r.sound[i])), uint32(len(r.sound[i]))
		if err := waveCall(waveInPrepareHeader, r.device, uintptr(unsafe.Pointer(h)), unsafe.Sizeof(*h)); err != nil {
			return err
		}
		if err := r.offer(h); err != nil {
			return err
		}
	}
	return waveCall(waveInStart, r.device)
}

func (r *Recording) offer(h *waveHeader) error {
	return waveCall(waveInAddBuffer, r.device, uintptr(unsafe.Pointer(h)), unsafe.Sizeof(*h))
}

// write puts the sound in the file as it comes, until Stop.
func (r *Recording) write() {
	tick := time.NewTicker(time.Second / 40)
	defer tick.Stop()
	for next := 0; ; {
		for r.take(next) {
			if r.offer(&r.headers[next]) != nil {
				return // the microphone is gone: what was said until now is kept
			}
			next = (next + 1) % len(r.headers)
		}
		select {
		case <-r.done:
			_ = waveCall(waveInReset, r.device) // gives back every buffer, the last one part full
			for range r.headers {
				r.take(next)
				next = (next + 1) % len(r.headers)
			}
			return
		case <-tick.C:
		}
	}
}

// take writes buffer i to the file if it is full, and empties it.
func (r *Recording) take(i int) bool {
	h := &r.headers[i]
	flags := atomic.LoadUint32(&h.flags)
	if flags&bufferDone == 0 {
		return false
	}
	sound := r.sound[i][:h.taken]
	if r.size < maxSeconds*sampleRate*2 {
		n, _ := r.file.Write(sound) // a full disk ends the recording there
		r.size += uint32(n)
	}
	r.level.Store(math.Float64bits(loudness(sound)))
	h.taken = 0
	atomic.StoreUint32(&h.flags, flags&^bufferDone)
	return true
}

// loudness is how loud pcm is, from 0, a quiet room, to 1.
func loudness(pcm []byte) float64 {
	const floor, ceiling = -50.0, -24.0 // decibels: a quiet room, and speech at a desk
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) / 32768
		sum += v * v
	}
	if sum == 0 {
		return 0
	}
	db := 10 * math.Log10(sum/float64(len(pcm)/2))
	return min(max((db-floor)/(ceiling-floor), 0), 1)
}

// Level is how loud the microphone is now, from 0, a quiet room, to 1. It
// takes no time, so it can be asked for while painting.
func (r *Recording) Level() float64 { return math.Float64frombits(r.level.Load()) }

// Stop ends the recording and completes its file. It is called once.
func (r *Recording) Stop() {
	close(r.done)
	r.written.Wait()
	r.release()
	r.pin.Unpin()
	_, _ = r.file.WriteAt(wavHeader(r.size), 0) // without it the file reads as empty, and is said to be
	_ = r.file.Close()
}

func (r *Recording) release() {
	_ = waveCall(waveInReset, r.device)
	for i := range r.headers {
		_ = waveCall(waveInUnprepareHeader, r.device, uintptr(unsafe.Pointer(&r.headers[i])), unsafe.Sizeof(r.headers[i]))
	}
	_ = waveCall(waveInClose, r.device)
}

func wavHeader(size uint32) []byte {
	var out bytes.Buffer
	writeWAVHeader(&out, size)
	return out.Bytes()
}
