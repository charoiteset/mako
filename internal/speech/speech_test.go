package speech

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wavOf is a WAV file of pcm, padded before it as Core Audio's are.
func wavOf(pcm []int16) []byte {
	var data, out bytes.Buffer
	chunk := func(id string, body []byte) {
		data.WriteString(id)
		_ = binary.Write(&data, binary.LittleEndian, uint32(len(body)))
		data.Write(body)
	}
	chunk("fmt ", make([]byte, 16))
	chunk("FLLR", make([]byte, 4044))
	var sound bytes.Buffer
	_ = binary.Write(&sound, binary.LittleEndian, pcm)
	chunk("data", sound.Bytes())
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(data.Len()+4))
	out.WriteString("WAVE")
	out.Write(data.Bytes())
	return out.Bytes()
}

func tone(seconds, loudness float64) []int16 {
	pcm := make([]int16, int(seconds*sampleRate))
	for i := range pcm {
		pcm[i] = int16(loudness * 32767 * math.Sin(float64(i)*2*math.Pi*220/sampleRate))
	}
	return pcm
}

func TestSilentHearsAShortWordInALongPause(t *testing.T) {
	word := append(append(tone(2, 0), tone(0.3, 0.02)...), tone(2, 0)...)
	for _, tc := range []struct {
		name string
		pcm  []int16
		want bool
	}{
		{"nothing recorded", nil, true},
		{"digital silence", tone(3, 0), true},
		{"room noise", tone(3, 0.001), true},
		{"a quiet word", word, false},
	} {
		path := filepath.Join(t.TempDir(), "a.wav")
		if err := os.WriteFile(path, wavOf(tc.pcm), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Silent(path); err != nil || got != tc.want {
			t.Errorf("%s: Silent = %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
}

func TestSoFarReadsARecordingWhoseHeaderIsNotDone(t *testing.T) {
	wav := wavOf(append(tone(1, 0), tone(2, 0.1)...))
	at := bytes.Index(wav, []byte("data"))
	copy(wav[at+4:], []byte{0, 0, 0, 0}) // as it is until the recording stops
	pcm, err := samples(soFar(wav))
	if err != nil || len(pcm) != len(tone(2, 0))*2 {
		t.Fatalf("%d bytes of sound, %v", len(pcm), err)
	}
	if soFar(wavOf(append(tone(3, 0), tone(0.5, 0.1)...))) != nil || soFar(wavOf(tone(3, 0))) != nil {
		t.Error("a language is told from too little")
	}
}

func FuzzSamples(f *testing.F) {
	f.Add(wavOf(tone(0.01, 0.5)))
	f.Add([]byte("RIFF\x00\x00\x00\x00WAVEdata\xff\xff\xff\xff\x01"))
	f.Add([]byte("RIFF\x00\x00\x00\x00WAVEjunk\xff\xff\xff\xff"))
	f.Fuzz(func(t *testing.T, wav []byte) {
		soFar(wav)
		if pcm, err := samples(wav); err == nil && len(pcm) > len(wav) {
			t.Fatalf("%d bytes of sound in a file of %d", len(pcm), len(wav))
		}
	})
}

func TestDownloadKeepsOnlyTheRightModel(t *testing.T) {
	model := []byte("a model")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(model) }))
	defer srv.Close()
	sum := sha256.Sum256(model)
	path := filepath.Join(t.TempDir(), "speech", "model.bin")

	if err := download(t.Context(), srv.URL, strings.Repeat("0", 64), path, func(int64) {}); err == nil {
		t.Fatal("a model with another checksum was taken")
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if err := download(t.Context(), srv.URL, hex.EncodeToString(sum[:]), path, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, model) {
		t.Fatalf("model = %q", got)
	}
}

func TestTidyJoinsLines(t *testing.T) {
	if got := tidy(" Add a button.\n Then run it. [BLANK_AUDIO]\n"); got != "Add a button. Then run it." {
		t.Fatalf("tidy = %q", got)
	}
}

func TestOnlyAsSpokenLeavesTheWords(t *testing.T) {
	for _, s := range Styles {
		if !s.Valid() || s.Rewrites() == (s == AsSpoken) {
			t.Errorf("%s: Valid = %v, Rewrites = %v", s, s.Valid(), s.Rewrites())
		}
	}
	if Style("pirate").Valid() {
		t.Error("an unknown style is valid")
	}
}
