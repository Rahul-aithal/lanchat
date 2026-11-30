// Package selfupdate checks GitHub Releases for a newer lanchat and replaces
// the running binary with it.
package selfupdate

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// BaseURL is the GitHub repository; tests point it at a local server.
var BaseURL = "https://github.com/Rahul-aithal/lanchat"

const maxBinary = 200 << 20

// Latest returns the newest release tag (e.g. "v1.2.0"). It follows the
// /releases/latest redirect rather than using the API, which is rate limited.
func Latest(ctx context.Context) (string, error) {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, BaseURL+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" || !strings.Contains(loc, "/releases/tag/") {
		return "", fmt.Errorf("unexpected response from %s (HTTP %d)", BaseURL, resp.StatusCode)
	}
	return path.Base(loc), nil
}

// Newer reports whether release tag latest is newer than current. Versions
// that aren't vX.Y.Z (e.g. "dev" builds) are never considered outdated.
func Newer(latest, current string) bool {
	l, ok1 := parse(latest)
	c, ok2 := parse(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// AssetName is the release file for this OS and CPU.
func AssetName() string {
	name := "lanchat-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// Update downloads release tag, verifies its checksum and replaces the
// running executable.
func Update(ctx context.Context, tag string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	asset := AssetName()
	base := BaseURL + "/releases/download/" + tag + "/"

	sums, err := fetch(ctx, base+"checksums.txt", 1<<20)
	if err != nil {
		return fmt.Errorf("download checksums: %w", err)
	}
	want, ok := checksum(sums, asset)
	if !ok {
		return fmt.Errorf("release %s has no build for %s/%s", tag, runtime.GOOS, runtime.GOARCH)
	}
	bin, err := fetch(ctx, base+asset, maxBinary)
	if err != nil {
		return fmt.Errorf("download %s: %w", asset, err)
	}
	if got := sha256.Sum256(bin); hex.EncodeToString(got[:]) != want {
		return errors.New("downloaded file failed checksum verification; not installed")
	}

	// Write next to the executable so the final rename stays on one filesystem.
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".lanchat-update-*")
	if err != nil {
		return permissionHint(err, exe)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return replace(tmp.Name(), exe)
}

// replace swaps in the new binary. Windows won't overwrite a running .exe but
// does allow renaming it, so the old one is moved aside first.
func replace(newPath, exe string) error {
	if runtime.GOOS != "windows" {
		return permissionHint(os.Rename(newPath, exe), exe)
	}
	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return permissionHint(err, exe)
	}
	if err := os.Rename(newPath, exe); err != nil {
		os.Rename(old, exe) // put the original back
		return err
	}
	return nil
}

// Cleanup removes the previous binary left behind by a Windows update.
func Cleanup() {
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
	}
}

func permissionHint(err error, exe string) error {
	if err != nil && errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("no permission to replace %s; run the update as administrator (e.g. sudo lanchat --update)", exe)
	}
	return err
}

func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("file too large")
	}
	return b, err
}

// checksum finds name in sha256sum-format output.
func checksum(sums []byte, name string) (string, bool) {
	sc := bufio.NewScanner(strings.NewReader(string(sums)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), true
		}
	}
	return "", false
}

// IsRelease reports whether v is a release version (vX.Y.Z), as opposed to a
// local or development build.
func IsRelease(v string) bool {
	_, ok := parse(v)
	return ok
}
