package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ironpark/mako/internal/wire/config"
)

// The model is Whisper Large V3 Turbo, as whisper.cpp's authors publish it,
// at one commit.
const (
	modelFile = "ggml-large-v3-turbo.bin"
	modelURL  = "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/" + modelFile
	modelSum  = "1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69"
	// ModelSize is how many bytes DownloadModel fetches.
	ModelSize = 1624555275
)

// ModelPath is where the speech model is kept.
func ModelPath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "speech", modelFile), nil
}

// HasModel reports whether the speech model is here, whole.
func HasModel() bool {
	path, err := ModelPath()
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Size() == ModelSize
}

// DownloadModel fetches the speech model, telling progress the bytes so far.
func DownloadModel(ctx context.Context, progress func(int64)) error {
	path, err := ModelPath()
	if err != nil {
		return err
	}
	return download(ctx, modelURL, modelSum, path, progress)
}

func download(ctx context.Context, url, sum, path string, progress func(int64)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("speech model: %s", res.Status)
	}
	// One name, so a download cut off is written over by the next.
	part, err := os.Create(path + ".part")
	if err != nil {
		return err
	}
	defer os.Remove(part.Name())
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(part, hash, &counter{report: progress}), res.Body)
	if err = errors.Join(err, part.Close()); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != sum {
		return fmt.Errorf("speech model: checksum %s, want %s", got, sum)
	}
	return os.Rename(part.Name(), path)
}

// counter reports the bytes written to it, the first and then every few
// megabytes.
type counter struct {
	n, told int64
	report  func(int64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	if c.told == 0 || c.n-c.told >= 8<<20 {
		c.told = c.n
		c.report(c.n)
	}
	return len(p), nil
}
