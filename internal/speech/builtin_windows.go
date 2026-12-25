package speech

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// BuiltIn is the speech recognition that comes with the system, nil where
// there is none. dir has the script that asks it.
func BuiltIn(dir string) Engine {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil
	}
	// Windows PowerShell and not PowerShell 7, which lacks System.Speech.
	powershell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	script := filepath.Join(dir, "windows-speech.ps1")
	for _, file := range []string{powershell, script} {
		if _, err := os.Stat(file); err != nil {
			return nil
		}
	}
	return helper{command: []string{powershell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script}}
}
