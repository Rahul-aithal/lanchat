package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Rahul-aithal/lanchat/p2p"
)

func TestInputHistory(t *testing.T) {
	node, err := p2p.New(p2p.Config{Nick: "me", Port: 47599, ListenPort: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	m := New(node, "")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	key := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	want := func(s string) {
		t.Helper()
		if got := m.ta.Value(); got != s {
			t.Fatalf("input = %q, want %q", got, s)
		}
	}

	key(tea.KeyUp) // no history yet: nothing happens
	want("")

	m.remember("hello")
	m.remember("line one\nline two")
	m.remember("line one\nline two") // consecutive duplicate is skipped
	if len(m.history) != 2 {
		t.Fatalf("history = %q", m.history)
	}

	m.ta.SetValue("draft")
	key(tea.KeyUp)
	want("line one\nline two")
	key(tea.KeyUp) // unedited multi-line entry: ↑ keeps going back
	want("hello")
	key(tea.KeyUp) // oldest: stays
	want("hello")
	key(tea.KeyDown)
	want("line one\nline two")
	key(tea.KeyDown) // back to what was being typed
	want("draft")
	key(tea.KeyDown)
	want("draft")

	// Editing a recalled multi-line entry: ↑ moves the cursor first.
	key(tea.KeyUp)
	m.ta.InsertString("!")
	key(tea.KeyUp)
	want("line one\nline two!")
	key(tea.KeyUp) // now on the first row
	want("hello")
}
