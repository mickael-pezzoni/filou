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

func TestPluginActions(t *testing.T) {
	d := t.TempDir()
	script(t, d, "a", `case $1 in
--actions) echo '[{"id":"vieux","title":"Cocher les vieux"},{"id":""}]' ;;
--action) [ "$2 $3" = "vieux /films" ] && echo '{"select":["x","masqué","../y"]}' ;;
esac
`)
	script(t, d, "b", "exit 1\n")                   // sans action
	script(t, d, "c", `echo '[{"name":"z"}]'`+"\n") // répond toujours des badges

	m := newModel("/films", "/autre")
	m.plugins = findPlugins(d)
	m.p[0].View = []Entry{{Name: "x"}, {Name: "y"}}
	m.p[0].All = append([]Entry{{Name: "masqué"}}, m.p[0].View...)
	m.Update(m.key("p")())
	if m.dlg.kind != dActions || len(m.dlg.acts) != 1 || m.dlg.paths2[0] != "a : Cocher les vieux" {
		t.Fatalf("%+v", m.dlg)
	}
	m.Update(m.runAction(m.dlg.acts[0])())
	if _, ok := m.sel["/films/x"]; !ok || len(m.sel) != 1 || m.status != "1 élément coché" {
		t.Fatal(m.sel, m.status)
	}
	// Réponse arrivée après un changement de dossier : ne rien cocher.
	m.sel = Selection{}
	r := m.runAction(m.dlg.acts[0])()
	m.p[0].Path = "/ailleurs"
	m.Update(r)
	if len(m.sel) != 0 {
		t.Fatal(m.sel)
	}
}
