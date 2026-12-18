package ui

import (
	"fmt"
	"strings"
	"testing"
)

func TestSplitFences(t *testing.T) {
	segs := splitFences("look:\n```go\nx := 1\n\ny := 2\n```\nand\n```\nraw\n```")
	if len(segs) != 4 || segs[0].text != "look:" || !segs[1].code || segs[1].lang != "go" ||
		segs[1].text != "x := 1\n\ny := 2" || segs[2].text != "and" || segs[3].text != "raw" {
		t.Fatalf("%+v", segs)
	}
	// unclosed fence: rest is code
	if s := splitFences("```\nabc"); len(s) != 1 || !s[0].code || s[0].text != "abc" {
		t.Fatalf("%+v", s)
	}
	if got := codeBlocks("a\n```\none\n```\nb\n```py\ntwo\n```"); strings.Join(got, "|") != "one|two" {
		t.Fatal(got)
	}
}

func TestSanitize(t *testing.T) {
	in := "red\x1b[31mtext\x07\r\nnext\tline‮evil"
	if got := sanitize(in); got != "red[31mtext\nnext    lineevil" {
		t.Fatalf("%q", got)
	}
}

func TestPayload(t *testing.T) {
	e := &entry{}
	e.msg.Text = "token below\n```\nsk-123\n```"
	if payload(e, false) != "sk-123" || payload(e, true) != e.msg.Text {
		t.Fatal("payload")
	}
	e.msg.Text = "plain sk-456"
	if payload(e, false) != "plain sk-456" {
		t.Fatal("plain payload")
	}
}

func TestNickColor(t *testing.T) {
	if nickColor("alex") != nickColor("alex") {
		t.Fatal("colour not stable")
	}
	seen := map[string]string{}
	for _, n := range []string{"alex", "priya", "sam", "rahul", "anon", "Alex", "a", "bob"} {
		c := nickColor(n)
		if len(c) != 7 || c[0] != '#' {
			t.Fatalf("%s: bad colour %q", n, c)
		}
		if other, dup := seen[c]; dup {
			t.Fatalf("%s and %s share %s", n, other, c)
		}
		seen[c] = n
	}
	// Fixed lightness: a few hues spread round the wheel stay readable on a
	// dark background (relative luminance well above black).
	for _, hue := range []float64{0, 60, 120, 180, 240, 300} {
		c := oklchHex(0.76, 0.14, hue)
		var r, g, b int
		fmt.Sscanf(c, "#%02x%02x%02x", &r, &g, &b)
		if lum := 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b); lum < 140 {
			t.Fatalf("hue %v → %s too dark (%.0f)", hue, c, lum)
		}
	}
}
