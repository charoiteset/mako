package speech

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// groqTimeout is short, as another engine may take over: Groq answers in a
// second or two.
const groqTimeout = 30 * time.Second

var groqURL = "https://api.groq.com/openai/v1/audio/transcriptions"

type groq struct {
	key func(context.Context) (string, error)
}

// Groq is Whisper on Groq's computers, which the recording is sent to. key
// gives the user's API key, asked for each time one is needed.
func Groq(key func(context.Context) (string, error)) Engine { return groq{key} }

func (groq) Close() {}

func (groq) Language(context.Context, string) (string, error) { return "", nil }

func (g groq) Transcribe(ctx context.Context, path, language string, names []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, groqTimeout)
	defer cancel()
	key, err := g.key(ctx)
	if err != nil {
		return "", err
	}
	wav, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	fields := map[string]string{"model": "whisper-large-v3-turbo", "response_format": "json"}
	if language != "" {
		fields["language"] = language
	}
	if len(names) > 0 {
		fields["prompt"] = glossary(names)
	}
	status, data, err := post(ctx, groqURL, strings.TrimSpace(key), wav, fields)
	if err != nil {
		return "", err
	}
	var out struct {
		Text  string `json:"text"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &out); err != nil || status != http.StatusOK {
		return "", fmt.Errorf("Groq: %s", cmp.Or(out.Error.Message, http.StatusText(status), firstLine(string(data))))
	}
	return tidy(out.Text), nil
}
