package ui

import (
	"encoding/base64"
	"os"

	"github.com/atotto/clipboard"
)

// copyToClipboard tries the OS clipboard first (pbcopy, Windows API,
// wl-copy/xclip/xsel) and falls back to the OSC 52 terminal escape, which
// works in most modern terminals and over SSH.
func copyToClipboard(s string) (how string) {
	if err := clipboard.WriteAll(s); err == nil {
		return "copied to clipboard"
	}
	os.Stdout.WriteString("\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(s)) + "\a")
	return "sent to terminal clipboard (OSC52) — if it didn't work, install wl-clipboard or xclip"
}

func readClipboard() (string, error) {
	return clipboard.ReadAll()
}
