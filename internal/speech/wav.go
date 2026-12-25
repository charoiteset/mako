package speech

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
)

const sampleRate = 16000 // what Whisper listens at

// quiet is the loudness, of 1, that no tenth of a second of a recording
// without speech reaches.
const quiet = 0.003

// Silent reports whether nothing is said in the recording at path. Whisper
// makes words up for silence, so it is not asked about any.
func Silent(path string) (bool, error) {
	wav, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	pcm, err := samples(wav)
	if err != nil {
		return false, err
	}
	return len(heard(pcm)) == 0, nil
}

// heard is pcm from its first sound on, empty without one.
func heard(pcm []byte) []byte {
	const window = sampleRate / 10 * 2
	for len(pcm) >= window {
		var sum float64
		for i := 0; i < window; i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) / 32768
			sum += v * v
		}
		if math.Sqrt(sum/(window/2)) >= quiet {
			return pcm
		}
		pcm = pcm[window:]
	}
	return nil
}

// samples is the data chunk of a WAV file. Core Audio pads its files with
// other chunks before it.
func samples(wav []byte) ([]byte, error) {
	size, body, err := dataChunk(wav)
	if err != nil {
		return nil, err
	}
	return body[:min(size, uint64(len(body)))], nil
}

// dataChunk is the size a WAV file gives its data chunk, and all that
// follows the chunk's header.
func dataChunk(wav []byte) (size uint64, body []byte, err error) {
	if len(wav) < 12 || !bytes.Equal(wav[:4], []byte("RIFF")) || !bytes.Equal(wav[8:12], []byte("WAVE")) {
		return 0, nil, errors.New("not a WAV file")
	}
	for rest := wav[12:]; len(rest) >= 8; {
		size, body = uint64(binary.LittleEndian.Uint32(rest[4:])), rest[8:]
		if string(rest[:4]) == "data" {
			return size, body, nil
		}
		next := size + size&1
		if next > uint64(len(body)) {
			break
		}
		rest = body[next:]
	}
	return 0, nil, errors.New("a WAV file with no sound in it")
}

// soFar is a recording still being made as a WAV file of its own: its header
// does not say yet how much sound follows. It is nil while that is too
// little to tell a language by.
func soFar(wav []byte) []byte {
	_, pcm, err := dataChunk(wav)
	const enough = sampleRate * 2 * 3 / 2 // bytes, a second and a half
	pcm = heard(pcm[:len(pcm)&^1])
	if err != nil || len(pcm) < enough {
		return nil
	}
	var out bytes.Buffer
	writeWAVHeader(&out, uint32(len(pcm)))
	out.Write(pcm)
	return out.Bytes()
}

// writeWAVHeader writes what goes before size bytes of sound.
func writeWAVHeader(out *bytes.Buffer, size uint32) {
	field := func(v any) { _ = binary.Write(out, binary.LittleEndian, v) } // a Buffer takes any
	out.WriteString("RIFF")
	field(36 + size)
	out.WriteString("WAVEfmt ")
	field(uint32(16))
	field([]uint16{1, 1}) // PCM, one channel
	field([]uint32{sampleRate, sampleRate * 2})
	field([]uint16{2, 16})
	out.WriteString("data")
	field(size)
}
