package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"v1.1.0", "v1.0.0", true},
		{"v1.10.0", "v1.9.3", true},
		{"v2.0.0", "v1.99.99", true},
		{"v1.0.0", "v1.0.0", false},
		{"v1.0.0", "v1.1.0", false},
		{"v1.1.0", "dev", false},
		{"v1.1.0", "2026.11.30", false},
		{"garbage", "v1.0.0", false},
	} {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestChecksum(t *testing.T) {
	sum := "8d05d5e53373e772eb920372d87e03c08c8358f3161b386cd8786308e98b2271"
	sums := []byte(sum + "  lanchat-darwin-amd64\n" + sum + " *lanchat-linux-amd64\n")
	if got, ok := checksum(sums, "lanchat-linux-amd64"); !ok || got != sum {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := checksum(sums, "lanchat-windows-amd64.exe"); ok {
		t.Fatal("found a missing asset")
	}
}

func TestLatestAndFetch(t *testing.T) {
	bin := []byte("new binary")
	h := sha256.Sum256(bin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v9.9.9", http.StatusFound)
		case "/releases/download/v9.9.9/checksums.txt":
			w.Write([]byte(hex.EncodeToString(h[:]) + "  " + AssetName() + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := BaseURL
	BaseURL = srv.URL
	defer func() { BaseURL = old }()

	tag, err := Latest(context.Background())
	if err != nil || tag != "v9.9.9" {
		t.Fatalf("Latest = %q, %v", tag, err)
	}
	sums, err := fetch(context.Background(), srv.URL+"/releases/download/v9.9.9/checksums.txt", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := checksum(sums, AssetName()); !ok || got != hex.EncodeToString(h[:]) {
		t.Fatalf("checksum lookup failed: %q", got)
	}
	if _, err := fetch(context.Background(), srv.URL+"/missing", 10); err == nil {
		t.Fatal("expected error for 404")
	}
}
