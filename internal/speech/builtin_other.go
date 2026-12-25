//go:build (!darwin && !windows) || ios

package speech

// BuiltIn is the speech recognition that comes with the system, nil where
// there is none.
func BuiltIn(string) Engine { return nil }
