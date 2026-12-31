package main

import (
	"context"
	"errors"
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
	ctx := context.Background()
	m.plugins = findPlugins(d)
	if len(m.plugins) != 3 || m.plugins[0].name != "a" {
		t.Fatal(m.plugins)
	}
	a, b, c := m.plugins[0], m.plugins[1], m.plugins[2]

	k, err := a.ask(ctx, "/films")
	reply(m, a, "/films", k, err)
	if k, ok := m.badge("/films", "x"); err != nil || !ok || k.Badge != "o�k" {
		t.Fatal(k, ok, err)
	}
	if _, ok := m.badge("/autre", "x"); ok || m.badgeWidth(m.p[0]) != 4 || m.badgeWidth(m.p[1]) != 0 {
		t.Fatal("badge au mauvais endroit")
	}
	if l := m.pluginInfo("/films", "x"); len(l) != 1 || l[0] != "a : détail" {
		t.Fatal(l)
	}
	if k, err := a.ask(ctx, "/autre"); err != nil || len(k) != 0 { // réponse vide admise
		t.Fatal(k, err)
	}

	// Une panne est signalée une seule fois et n'efface que ses propres badges.
	_, err = b.ask(ctx, "/films")
	reply(m, b, "/films", nil, err)
	if m.status != "Plugin b : cassé" {
		t.Fatal(m.status)
	}
	m.status = ""
	reply(m, b, "/films", nil, err)
	if _, ok := m.badge("/films", "x"); m.status != "" || !ok {
		t.Fatal(m.status, ok)
	}
	if _, err = c.ask(ctx, "/films"); err == nil || !strings.Contains(err.Error(), "illisible") {
		t.Fatal(err)
	}
	// Panne du plugin lui-même : ses badges périmés disparaissent.
	reply(m, a, "/films", nil, err)
	if _, ok := m.badge("/films", "x"); ok {
		t.Fatal("badge périmé")
	}
}

func TestPluginBadgeInView(t *testing.T) {
	m := newModel("/films", "/autre")
	m.w, m.h = 100, 20
	pl := &Plugin{name: "a", busy: map[string]*request{}, marks: map[string]map[string]Mark{"/films": {"x": {Badge: "beaucoup trop long"}}}}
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

func TestPluginRecovery(t *testing.T) {
	m := newModel("/films", "/autre")
	pl := &Plugin{name: "a", busy: map[string]*request{}, errs: map[string]string{}, marks: map[string]map[string]Mark{}}
	m.plugins = []*Plugin{pl}
	got := func(dir string, err error) { reply(m, pl, dir, nil, err) }
	down := errors.New("en panne")

	// Le message reste tant qu'un des deux dossiers est en panne, puis s'efface.
	got("/films", down)
	got("/autre", down)
	got("/films", nil)
	if m.status != "Plugin a : en panne" || !m.bad {
		t.Fatal(m.status)
	}
	got("/autre", nil)
	if m.status != "" || m.bad {
		t.Fatal(m.status)
	}
	// Une nouvelle panne est de nouveau signalée ; un autre message est gardé.
	got("/films", down)
	if m.status == "" {
		t.Fatal("panne non signalée")
	}
	m.say("Copie : 1 élément")
	got("/films", nil)
	if m.status != "Copie : 1 élément" {
		t.Fatal(m.status)
	}
	// Deux pannes différentes : la seconde finie, montrer celle qui reste.
	got("/films", down)
	got("/autre", errors.New("trop lent"))
	got("/autre", nil)
	if m.status != "Plugin a : en panne" || !m.bad {
		t.Fatal(m.status)
	}
	// Dossier quitté : sa panne ne compte plus.
	m.p[0].Path = "/ailleurs"
	got("/ailleurs", nil)
	if m.status != "" || len(pl.errs) != 0 {
		t.Fatal(m.status, pl.errs)
	}
}

func TestPluginPace(t *testing.T) {
	m := newModel("/films", "/autre")
	pl := &Plugin{name: "a", busy: map[string]*request{}, errs: map[string]string{}, marks: map[string]map[string]Mark{}}
	m.plugins = []*Plugin{pl}
	start := time.Now()
	asked := func(after time.Duration) bool {
		n := len(pl.busy)
		m.refreshPlugins(start.Add(after))
		return len(pl.busy) > n
	}
	// answer termine les demandes en cours, comme si elles avaient duré took.
	answer := func(took time.Duration, err error) {
		start = time.Now()
		for d, q := range pl.busy {
			q.start = start.Add(-took)
			m.gotMarks(marksMsg{pl, d, nil, err, q})
		}
	}
	if !asked(0) || len(pl.busy) != 2 {
		t.Fatal(pl.busy)
	}
	if asked(time.Hour) {
		t.Fatal("demandes empilées")
	}
	answer(0, nil) // rapide : 2 secondes, malgré un battement un peu en avance
	if asked(time.Second) || !asked(1900*time.Millisecond) {
		t.Fatal("rythme normal")
	}
	answer(7*time.Second, nil) // lent : repos de 7 secondes
	if asked(6*time.Second) || !asked(7*time.Second) {
		t.Fatal("rythme lent")
	}
	answer(20*time.Second, errors.New("x")) // panne : ne pas attendre 20 secondes
	if !asked(2 * time.Second) {
		t.Fatal("rythme après une panne")
	}

	// Changer de dossier arrête la demande devenue inutile et ignore sa réponse.
	old, stopped := pl.busy["/films"], false
	old.cancel = func() { stopped = true }
	m.p[0].Path = "/neuf"
	m.askPlugins("/neuf")
	if !stopped || len(pl.busy) != 2 || pl.busy["/neuf"] == nil {
		t.Fatal(stopped, pl.busy)
	}
	m.gotMarks(marksMsg{pl, "/films", nil, errors.New("arrêté"), old})
	if len(pl.busy) != 2 || strings.Contains(m.status, "arrêté") {
		t.Fatal(pl.busy, m.status)
	}

	f := filepath.Join(t.TempDir(), "reglages")
	for in, want := range map[string]time.Duration{"": pluginEvery, "delai_plugins = 5": 5 * time.Second, "delai_plugins=0,5\n": 500 * time.Millisecond, "delai_plugins = 0": 0, "delai_plugins = NaN": 0, "delai_plugins = x": 0} {
		os.WriteFile(f, []byte(in), 0o644)
		d, err := readEvery(f)
		if (want == 0) != (err != nil) || want != 0 && d != want || want == 0 && d != pluginEvery {
			t.Errorf("%q : %v, %v", in, d, err)
		}
	}
}

// reply simule la réponse immédiate d'un plugin.
func reply(m *Model, pl *Plugin, dir string, marks map[string]Mark, err error) {
	q := &request{start: time.Now(), cancel: func() {}}
	pl.busy[dir] = q
	m.gotMarks(marksMsg{pl, dir, marks, err, q})
}
