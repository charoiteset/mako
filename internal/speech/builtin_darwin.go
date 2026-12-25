//go:build !ios

package speech

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// BuiltIn is the speech recognition that comes with the system, nil where
// there is none. dir has the program that asks it.
func BuiltIn(dir string) Engine {
	// macOS 26 is the first with the recognition the program uses.
	version, err := syscall.Sysctl("kern.osproductversion")
	major, _, _ := strings.Cut(version, ".")
	if n, _ := strconv.Atoi(major); err != nil || n < 26 {
		return nil
	}
	program := filepath.Join(dir, "apple-speech")
	if _, err := os.Stat(program); err != nil {
		return nil
	}
	return helper{command: []string{program}, names: true}
}
