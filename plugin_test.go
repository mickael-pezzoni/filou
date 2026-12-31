package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPlugins(t *testing.T) {
	d := t.TempDir()
	script(t, d, "a.sh", `[ "$1" = /films ] && echo '[{"name":"x","badge":"o\u001bk","color":"green","info":"détail"}]'`+"\ntrue\n")
	script(t, d, "b", "echo cassé >&2; echo suite >&2; exit 1\n")
	script(t, d, "c", "echo bonjour\n")
	os.WriteFile(filepath.Join(d, "notes.txt"), nil, 0o644) // non exécutable : ignoré

	m := newModel("/films", "/autre")
	m.p[0].View = []Entry{{Name: "x"}, {Name: "y"}}
	m.plugins = findPlugins(d)
	if len(m.plugins) != 3 || m.plugins[0].name != "a" {
		t.Fatal(m.plugins)
	}
	a, b, c := m.plugins[0], m.plugins[1], m.plugins[2]

	k, err := a.ask("/films")
	m.gotMarks(marksMsg{a, "/films", k, err})
	if k, ok := m.badge("/films", "x"); err != nil || !ok || k.Badge != "o�k" {
		t.Fatal(k, ok, err)
	}
	if _, ok := m.badge("/autre", "x"); ok || m.badgeWidth(m.p[0]) != 4 || m.badgeWidth(m.p[1]) != 0 {
		t.Fatal("badge au mauvais endroit")
	}
	if l := m.pluginInfo("/films", "x"); len(l) != 1 || l[0] != "a : détail" {
		t.Fatal(l)
	}
	if k, err := a.ask("/autre"); err != nil || len(k) != 0 { // réponse vide admise
		t.Fatal(k, err)
	}

	// Une panne est signalée une seule fois et n'efface que ses propres badges.
	_, err = b.ask("/films")
	m.gotMarks(marksMsg{b, "/films", nil, err})
	if m.status != "Plugin b : cassé" {
		t.Fatal(m.status)
	}
	m.status = ""
	m.gotMarks(marksMsg{b, "/films", nil, err})
	if _, ok := m.badge("/films", "x"); m.status != "" || !ok {
		t.Fatal(m.status, ok)
	}
	if _, err = c.ask("/films"); err == nil || !strings.Contains(err.Error(), "illisible") {
		t.Fatal(err)
	}
	// Panne du plugin lui-même : ses badges périmés disparaissent.
	m.gotMarks(marksMsg{a, "/films", nil, err})
	if _, ok := m.badge("/films", "x"); ok {
		t.Fatal("badge périmé")
	}
}

func TestPluginBadgeInView(t *testing.T) {
	m := newModel("/films", "/autre")
	m.w, m.h = 100, 20
	pl := &Plugin{name: "a", busy: map[string]bool{}, marks: map[string]map[string]Mark{"/films": {"x": {Badge: "beaucoup trop long"}}}}
	m.plugins = []*Plugin{pl}
	m.p[0].View = []Entry{{Name: "x", Mtime: time.Now()}, {Name: "y"}}
	lines := strings.Split(m.panel(0, 50), "\n")
	if !strings.Contains(lines[2], "beaucoup …") {
		t.Fatal(lines[2])
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w != 50 {
			t.Fatalf("largeur %d : %q", w, l)
		}
	}
}
