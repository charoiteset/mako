// Package speech turns what is said into text: it records this machine's
// microphone, transcribes with the engine the user chose, and can put the
// words into another style with an installed agent.
package speech

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ironpark/mako/internal/sys/safeexec"
)

// ErrNoEngine says whisper.cpp is not installed.
var ErrNoEngine = errors.New("whisper.cpp is not installed")

// An Engine transcribes. One is had as recording begins, and closed once the
// words are back.
type Engine interface {
	// Transcribe is what is said in the WAV file at path. names are words it
	// is likely to hold, such as the project's files, which are then heard as
	// such. language is Language's, or "" to have it told from the whole
	// recording.
	Transcribe(ctx context.Context, path, language string, names []string) (string, error)
	// Language is the language spoken in the recording under way at path, ""
	// when that is not known yet, or is no help to Transcribe.
	Language(ctx context.Context, path string) (string, error)
	Close()
}

// whisper is a whisper.cpp server with the model loaded. It is started early,
// so the model loads while the user talks, and holds about 2 GB until closed.
type whisper struct {
	url    string
	cmd    *exec.Cmd
	exited chan struct{}
}

// HasWhisper reports whether whisper.cpp is installed.
func HasWhisper() bool {
	_, err := findWhisper()
	return err == nil
}

// StartWhisper starts whisper.cpp, and does not wait for the model to load.
func StartWhisper() (Engine, error) {
	program, err := findWhisper()
	if err != nil {
		return nil, ErrNoEngine
	}
	model, err := ModelPath()
	if err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(program, "--model", model, "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--language", "auto", "--no-timestamps", "--suppress-nst")
	if err := safeexec.Start(cmd); err != nil {
		return nil, err
	}
	e := &whisper{url: "http://127.0.0.1:" + strconv.Itoa(port), cmd: cmd, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait() // killed by Close, or its exit is reported by ready
		close(e.exited)
	}()
	return e, nil
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Close stops the engine and frees the model.
func (e *whisper) Close() {
	_ = e.cmd.Process.Kill() // it may have exited already
	<-e.exited
}

func (e *whisper) ready(ctx context.Context) error {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.url+"/health", nil)
		if err != nil {
			return err
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.exited:
			return errors.New("whisper.cpp stopped before it could transcribe")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (e *whisper) Transcribe(ctx context.Context, path, language string, names []string) (string, error) {
	wav, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	fields := map[string]string{"response_format": "json", "language": cmp.Or(language, "auto")}
	if len(names) > 0 {
		fields["prompt"] = glossary(names)
	}
	out, err := e.infer(ctx, wav, fields)
	return tidy(out.Text), err
}

// Language is "" while too little is said to tell. Whisper takes as long to tell it as to
// transcribe, so it is asked while the user still talks.
func (e *whisper) Language(ctx context.Context, path string) (string, error) {
	wav, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if wav = soFar(wav); wav == nil {
		return "", nil
	}
	out, err := e.infer(ctx, wav, map[string]string{
		"response_format": "verbose_json", "language": "auto", "detect_language": "true",
		"no_language_probabilities": "true", // each would take another pass
	})
	return out.Language, err
}

type inference struct {
	Text     string `json:"text"`
	Error    string `json:"error"`
	Language string `json:"language"`
}

func (e *whisper) infer(ctx context.Context, wav []byte, fields map[string]string) (out inference, err error) {
	if err := e.ready(ctx); err != nil {
		return out, err
	}
	status, data, err := post(ctx, e.url+"/inference", "", wav, fields)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil || status != http.StatusOK || out.Error != "" {
		return out, fmt.Errorf("whisper.cpp: %d: %s", status, firstLine(string(data)))
	}
	return out, nil
}

// glossary is the prompt that has Whisper hear names as they are written.
func glossary(names []string) string { return "Glossary: " + strings.Join(names, ", ") + "." }

// post sends wav to url as a form with fields, and key when there is one.
func post(ctx context.Context, url, key string, wav []byte, fields map[string]string) (status int, answer []byte, err error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "speech.wav")
	if err != nil {
		return 0, nil, err
	}
	if _, err := part.Write(wav); err != nil {
		return 0, nil, err
	}
	for k, v := range fields {
		if err := form.WriteField(k, v); err != nil {
			return 0, nil, err
		}
	}
	if err := form.Close(); err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	answer, err = io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return res.StatusCode, answer, err
}

var lineBreak = regexp.MustCompile(`\s*\n\s*`)

// tidy joins the lines whisper.cpp breaks speech into, and drops its mark
// for a stretch without any.
func tidy(s string) string {
	return strings.TrimSpace(lineBreak.ReplaceAllString(strings.ReplaceAll(s, "[BLANK_AUDIO]", ""), " "))
}
