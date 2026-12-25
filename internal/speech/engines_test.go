package speech

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func recording(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "speech.wav")
	if err := os.WriteFile(path, wavOf(tone(1, 0.5)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func groqAt(t *testing.T, answer http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(answer)
	was := groqURL
	groqURL = server.URL
	t.Cleanup(func() { groqURL = was; server.Close() })
}

func TestGroqIsSentTheRecordingAndNames(t *testing.T) {
	path := recording(t)
	want, _ := os.ReadFile(path)
	groqAt(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer k" {
			t.Errorf("Authorization = %q", got)
		}
		for field, want := range map[string]string{
			"model": "whisper-large-v3-turbo", "prompt": "Glossary: Mako, main.go.", "language": "",
		} {
			if got := r.FormValue(field); got != want {
				t.Errorf("%s = %q, want %q", field, got, want)
			}
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("no recording: %v", err)
			return
		}
		if got, _ := io.ReadAll(file); string(got) != string(want) {
			t.Errorf("%d bytes of recording, want %d", len(got), len(want))
		}
		io.WriteString(w, `{"text":" Open main.go. "}`)
	})
	engine := Groq(func(context.Context) (string, error) { return " k\n", nil })
	got, err := engine.Transcribe(t.Context(), path, "", []string{"Mako", "main.go"})
	if got != "Open main.go." || err != nil {
		t.Fatalf("Transcribe = %q, %v", got, err)
	}
}

func TestGroqSaysWhatIsWrong(t *testing.T) {
	path := recording(t)
	key := func(context.Context) (string, error) { return "k", nil }
	for name, c := range map[string]struct {
		status       int
		answer, want string
	}{
		"a bad key":        {http.StatusUnauthorized, `{"error":{"message":"Invalid API Key"}}`, "Invalid API Key"},
		"a page, not JSON": {http.StatusBadGateway, "<html>", "Bad Gateway"},
	} {
		groqAt(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			io.WriteString(w, c.answer)
		})
		if _, err := Groq(key).Transcribe(t.Context(), path, "", nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
	none := errors.New("no key")
	_, err := Groq(func(context.Context) (string, error) { return "", none }).Transcribe(t.Context(), path, "", nil)
	if !errors.Is(err, none) {
		t.Errorf("without a key: %v", err)
	}
}

func TestHelperPrintsTheWords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper here is a shell script")
	}
	program := filepath.Join(t.TempDir(), "helper")
	script := "#!/bin/sh\n[ -f \"$1\" ] || { echo 'no such recording' >&2; exit 1; }\necho heard $2 and $3\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	engine := helper{command: []string{program}, names: true}
	if got, err := engine.Transcribe(t.Context(), recording(t), "", []string{"a b", "$c"}); got != "heard a b and $c" || err != nil {
		t.Errorf("Transcribe = %q, %v", got, err)
	}
	unnamed := helper{command: []string{program}}
	if got, err := unnamed.Transcribe(t.Context(), recording(t), "", []string{"a"}); got != "heard and" || err != nil {
		t.Errorf("without names: %q, %v", got, err)
	}
	if _, err := engine.Transcribe(t.Context(), "/none", "", nil); err == nil || err.Error() != "no such recording" {
		t.Errorf("err = %v, want the program's own", err)
	}
}

func TestUnzipKeepsToItsFolder(t *testing.T) {
	pack := func(names ...string) string {
		path := filepath.Join(t.TempDir(), "w.zip")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		z := zip.NewWriter(f)
		for _, name := range names {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			io.WriteString(w, name)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	dir := filepath.Join(t.TempDir(), "whisper.cpp")
	if err := unzip(pack("Release/", "Release/whisper-server.exe"), dir); err != nil {
		t.Fatal(err)
	}
	server := filepath.Join(dir, "Release", "whisper-server.exe")
	if got, _ := os.ReadFile(server); string(got) != "Release/whisper-server.exe" {
		t.Errorf("unpacked %q", got)
	}
	if err := unzip(pack("ok", "../out"), dir+"2"); err == nil {
		t.Error("a file outside the folder was unpacked")
	}
	if _, err := os.Stat(dir + "2"); err == nil {
		t.Error("half a folder was left")
	}
}
