//go:build !no_ssh

// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func longReader() terminalModel {
	body := strings.Repeat("An ordinary line of text in the reader.\n", 100)
	m := terminalModel{width: 40, height: 8, dashboard: Dashboard{Pages: []Page{{ID: "home", Name: "Home", Widgets: []Widget{{ID: "note", Kind: "notes", Title: "Notes"}}}}}}
	loaded, _ := m.Update(terminalLoaded{data: widgetData{Title: "Notes", Data: noteData{Text: body}}})
	return loaded.(terminalModel)
}

func TestReaderScroll(t *testing.T) {
	m := longReader()
	update := func(msg tea.Msg) { next, _ := m.Update(msg); m = next.(terminalModel) }
	key := func(code rune) { update(tea.KeyPressMsg{Code: code}) }
	if len(m.wrapped) < 100 {
		t.Fatal("missing lines")
	}

	first := &m.wrapped[0]
	key(tea.KeySpace)
	if m.scroll <= 1 || m.scroll >= m.lastLine() {
		t.Fatal("space did not advance a screen", m.scroll)
	}
	key(tea.KeyEnd)
	for range 10 {
		key(tea.KeyPgDown)
	}
	if m.scroll != m.lastLine() || !strings.Contains(m.View().Content, "100%") {
		t.Fatal("end of reader", m.scroll, m.lastLine(), m.View().Content)
	}
	key(tea.KeyBackspace)
	if m.scroll >= m.lastLine() || &m.wrapped[0] != first {
		t.Fatal("scroll stuck or text rewrapped")
	}
	update(terminalLoaded{generation: 99})
	if &m.wrapped[0] != first {
		t.Fatal("stale update changed the view")
	}
	key(tea.KeyHome)
	if m.scroll != 0 {
		t.Fatal("home did not return to first line")
	}
	update(tea.WindowSizeMsg{Width: 16, Height: 9})
	if len(m.wrapped) < 200 {
		t.Fatal("narrow reader did not reflow")
	}
	for _, line := range strings.Split(m.View().Content, "\n") {
		if ansi.StringWidth(line) > 16 {
			t.Fatalf("line too wide: %q", line)
		}
	}
	key(tea.KeyEnd)
	update(tea.WindowSizeMsg{Width: 100, Height: 24})
	if m.scroll != m.lastLine() {
		t.Fatal("resize left reader beyond the end")
	}
}

func BenchmarkReaderScroll(b *testing.B) {
	for _, mode := range []string{"reflow", "cached"} {
		b.Run(mode, func(b *testing.B) {
			m := longReader()
			b.ReportAllocs()
			for b.Loop() {
				m.scroll = (m.scroll + 1) % m.lastLine()
				if mode == "reflow" {
					m.reflow()
				}
				_ = m.View()
			}
		})
	}
}
