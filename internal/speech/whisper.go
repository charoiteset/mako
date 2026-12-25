package speech

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/ironpark/mako/internal/sys/safeexec"
)

// ErrNoHomebrew says whisper.cpp cannot be installed on this Mac, which only
// Homebrew has it for.
var ErrNoHomebrew = errors.New("Homebrew is needed first: https://brew.sh")

// The Windows programs are whisper.cpp's own, of one release.
const whisperRelease = "https://github.com/ggml-org/whisper.cpp/releases/download/b5907/"

var whisperZips = map[string]struct{ file, sum string }{
	"amd64": {"whisper-bin-x64.zip", "ecca07b277d943e9b9f4712856a144b857271a6b333104e511e1988e80db582b"},
	"arm64": {"whisper-bin-win-cpu-arm64.zip", "4e522946827dcbc517d3cd7ee8d6cfe760e8143076924ac8513622694aa3ccfd"},
}

// unpackedWhisper is the folder whisper.cpp is unpacked in on Windows.
func unpackedWhisper() (string, error) {
	model, err := ModelPath()
	return filepath.Join(filepath.Dir(model), "whisper.cpp"), err
}

func findWhisper() (string, error) {
	if dir, err := unpackedWhisper(); err == nil && runtime.GOOS == "windows" {
		if found, _ := filepath.Glob(filepath.Join(dir, "*", "whisper-server.exe")); len(found) > 0 {
			return found[0], nil
		}
	}
	return safeexec.FindBinary("whisper-server")
}

// GetWhisper installs what Whisper lacks here: whisper.cpp, then the model,
// of which progress is told the bytes so far.
func GetWhisper(ctx context.Context, progress func(int64)) error {
	if !HasWhisper() {
		if err := installWhisper(ctx); err != nil {
			return err
		}
	}
	if HasModel() {
		return nil
	}
	return DownloadModel(ctx, progress)
}

// DeleteWhisper deletes the model, and whisper.cpp where Mako unpacked it.
// Homebrew's is left: it is small, and other programs may use it.
func DeleteWhisper() error {
	model, err := ModelPath()
	if err != nil {
		return err
	}
	dir, err := unpackedWhisper()
	if err != nil {
		return err
	}
	if err := os.Remove(model); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(dir)
}

func installWhisper(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		brew, err := safeexec.FindBinary("brew")
		if err != nil {
			return ErrNoHomebrew
		}
		if out, err := safeexec.CombinedOutput(exec.CommandContext(ctx, brew, "install", "whisper-cpp")); err != nil {
			return fmt.Errorf("brew install whisper-cpp: %w: %s", err, lastLine(string(out)))
		}
		if !HasWhisper() {
			return ErrNoEngine
		}
		return nil
	}
	build, ok := whisperZips[runtime.GOARCH]
	if !ok {
		return ErrNoEngine
	}
	dir, err := unpackedWhisper()
	if err != nil {
		return err
	}
	file := dir + ".zip"
	if err := download(ctx, whisperRelease+build.file, build.sum, file, func(int64) {}); err != nil {
		return err
	}
	defer os.Remove(file)
	return unzip(file, dir)
}

// unzip unpacks file as the folder dir, all of it or nothing.
func unzip(file, dir string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	part := dir + ".part"
	if err := errors.Join(os.RemoveAll(part), os.RemoveAll(dir)); err != nil {
		return err
	}
	defer os.RemoveAll(part)
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !filepath.IsLocal(f.Name) {
			return fmt.Errorf("%s: a file outside its folder: %s", filepath.Base(file), f.Name)
		}
		if err := unzipFile(f, filepath.Join(part, f.Name)); err != nil {
			return err
		}
	}
	return os.Rename(part, dir)
}

func unzipFile(f *zip.File, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
