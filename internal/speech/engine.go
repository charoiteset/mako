// Package speech turns what is said into text on this machine: it records
// the microphone, transcribes with whisper.cpp, and can put the words into
// another style with an installed agent.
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

// An Engine is a whisper.cpp server with the model loaded. One is started as
// recording begins, so the model loads while the user talks, and is closed
// once the words are back: it holds about 2 GB.
type Engine struct {
	url    string
	cmd    *exec.Cmd
	exited chan struct{}
}

// HasEngine reports whether whisper.cpp is installed.
func HasEngine() bool {
	_, err := safeexec.FindBinary("whisper-server")
	return err == nil
}

// StartEngine starts whisper.cpp, and does not wait for the model to load.
func StartEngine() (*Engine, error) {
	program, err := safeexec.FindBinary("whisper-server")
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
	e := &Engine{url: "http://127.0.0.1:" + strconv.Itoa(port), cmd: cmd, exited: make(chan struct{})}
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
func (e *Engine) Close() {
	_ = e.cmd.Process.Kill() // it may have exited already
	<-e.exited
}

func (e *Engine) ready(ctx context.Context) error {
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

// Transcribe is what is said in the WAV file at path. names are words it is
// likely to hold, such as the project's files, which are then heard as such.
// language is Language's, or "" to have it told from the whole recording.
func (e *Engine) Transcribe(ctx context.Context, path, language string, names []string) (string, error) {
	wav, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	fields := map[string]string{"response_format": "json", "language": cmp.Or(language, "auto")}
	if len(names) > 0 {
		fields["prompt"] = "Glossary: " + strings.Join(names, ", ") + "."
	}
	out, err := e.infer(ctx, wav, fields)
	return tidy(out.Text), err
}

// Language is the language spoken in the recording under way at path, "" when
// too little is said to tell. Whisper takes as long to tell it as to
// transcribe, so it is asked while the user still talks.
func (e *Engine) Language(ctx context.Context, path string) (string, error) {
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

func (e *Engine) infer(ctx context.Context, wav []byte, fields map[string]string) (out inference, err error) {
	if err := e.ready(ctx); err != nil {
		return out, err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "speech.wav")
	if err != nil {
		return out, err
	}
	if _, err := part.Write(wav); err != nil {
		return out, err
	}
	for k, v := range fields {
		if err := form.WriteField(k, v); err != nil {
			return out, err
		}
	}
	if err := form.Close(); err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url+"/inference", &body)
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil || res.StatusCode != http.StatusOK || out.Error != "" {
		return out, fmt.Errorf("whisper.cpp: %s: %s", res.Status, firstLine(string(data)))
	}
	return out, nil
}

var lineBreak = regexp.MustCompile(`\s*\n\s*`)

// tidy joins the lines whisper.cpp breaks speech into, and drops its mark
// for a stretch without any.
func tidy(s string) string {
	return strings.TrimSpace(lineBreak.ReplaceAllString(strings.ReplaceAll(s, "[BLANK_AUDIO]", ""), " "))
}
