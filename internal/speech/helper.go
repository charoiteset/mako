package speech

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os/exec"
	"slices"
	"time"

	"github.com/ironpark/mako/internal/sys/safeexec"
)

// helper is an engine that is a program: it is given the WAV file, and the
// names if it takes them, and prints the words.
type helper struct {
	command []string
	names   bool
}

func (helper) Close() {}

func (helper) Language(context.Context, string) (string, error) { return "", nil }

func (h helper) Transcribe(ctx context.Context, path, _ string, names []string) (string, error) {
	args := append(slices.Clone(h.command[1:]), path)
	if h.names {
		args = append(args, names...)
	}
	cmd := exec.CommandContext(ctx, h.command[0], args...)
	cmd.WaitDelay = time.Second
	var out, failure bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &failure
	if err := safeexec.Run(cmd); err != nil {
		return "", cmp.Or(ctx.Err(), said(failure.String()), err)
	}
	return tidy(out.String()), nil
}

// said is the error a program wrote, nil if it wrote none.
func said(stderr string) error {
	if line := firstLine(stderr); line != "" {
		return errors.New(line)
	}
	return nil
}
