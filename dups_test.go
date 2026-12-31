package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// big fabrique un contenu assez gros pour être pris en compte.
func big(s string) string { return strings.Repeat(s, 2_000_000/len(s)) }

func search(hidden bool, roots ...string) *DupSearch {
	s := newDupSearch(roots, hidden)
	r := s.run().(dupDoneMsg)
	s.Groups, s.Unread, s.Stopped, s.Running = r.groups, r.unread, r.stopped, false
	return s
}

func TestDupsFind(t *testing.T) {
	d := t.TempDir()
	a := put(t, d+"/film.mkv", big("a"))
	b := put(t, d+"/sous/film (2).mkv", big("a"))
	// Même taille et mêmes extraits, mais un octet diffère ailleurs.
	x := []byte(big("a"))
	x[300_000] = 'z'
	put(t, d+"/presque.mkv", string(x))
	put(t, d+"/autre.mkv", big("b"))
	put(t, d+"/p1", "petit")
	put(t, d+"/p2", "petit")
	put(t, d+"/.cache/film", big("a"))
	put(t, d+"/.Trash-0/files/film", big("a"))
	os.Symlink(a, d+"/lien")

	s := search(false, d)
	if len(s.Groups) != 1 || len(s.Groups[0]) != 2 || s.Groups[0][0].Path != a || s.Groups[0][1].Path != b || s.gain() != 2_000_000 {
		t.Fatalf("%+v", s.files())
	}
	if s = search(true, d); len(s.files()) != 3 {
		t.Fatalf("fichiers cachés : %d", len(s.files()))
	}
	// Dossiers qui se recouvrent : chaque fichier compte une fois.
	if s = search(false, d, d+"/sous"); len(s.files()) != 2 {
		t.Fatalf("recouvrement : %d", len(s.files()))
	}
}

func TestDupsHardLinks(t *testing.T) {
	d := t.TempDir()
	a := put(t, d+"/torrent.mkv", big("a"))
	os.Link(a, d+"/film.mkv")
	if s := search(false, d); len(s.Groups) != 0 {
		t.Fatal("un lien physique n'est pas un doublon")
	}
	c := put(t, d+"/c.mkv", big("a"))
	s := search(false, d)
	s.markAll()
	if m, g := s.marked(); len(m) != 1 || m[0] != c || g != 2_000_000 {
		t.Fatal(m, g)
	}
}

func TestDupsKeepOne(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/1", big("a"))
	put(t, d+"/2", big("a"))
	s := search(false, d)
	f := s.files()
	if s.toggle(f[0]) != nil || s.toggle(f[1]) == nil || f[1].Mark {
		t.Fatal("on ne doit pas pouvoir tout cocher")
	}
}

func TestDupsGuard(t *testing.T) {
	d := t.TempDir()
	o := otherDisk(t)
	a, b := put(t, d+"/a", big("a")), put(t, d+"/bb", big("a"))
	c := put(t, o+"/ccc", big("a")) // sur un autre disque
	s := search(false, d, o)
	s.markAll()
	g := s.guard()
	os.Remove(a) // l'exemplaire gardé disparaît
	st := do(&Job{Kind: KDelete, Sources: []string{b, c}, guard: g})
	if len(st.Errors) != 2 || !exists(b) || !exists(c) {
		t.Fatal(st.Errors)
	}
	s.refresh()
	for _, f := range s.files() {
		f.Mark = f.Path == c
	}
	clear(t, do(&Job{Kind: KDelete, Sources: []string{c}, guard: s.guard()}))
	gone(t, c)
	want(t, b, big("a"))
	noParts(t, o)
	if s.refresh(); len(s.Groups) != 0 {
		t.Fatal("plus de doublon")
	}
	// Un seul fichier vu par deux chemins.
	os.Symlink(d, o+"/vue")
	if distinct(b, o+"/vue/bb") == nil {
		t.Fatal("même fichier non détecté")
	}
	want(t, b, big("a"))
}

func TestDupsStop(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/1", big("a"))
	put(t, d+"/2", big("a"))
	s := newDupSearch([]string{d}, false)
	s.cancel()
	if r := s.run().(dupDoneMsg); !r.stopped || len(r.groups) != 0 {
		t.Fatal("arrêt ignoré")
	}
}

func TestDupsUI(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a, b := put(t, d+"/films/a.mkv", big("a")), put(t, d+"/films/copie de a.mkv", big("a"))
	m := newModel(d, d)
	m.w, m.h = 100, 24
	m.sel.add(d+"/films", Entry{Name: "films", Dir: true})
	press := func(k rune) { m.Update(tea.KeyPressMsg{Code: k, Text: string(k)}) }
	press('f')
	if !m.searching() || len(m.sel) != 0 || m.dlg.kind != dDup {
		t.Fatal("recherche non lancée")
	}
	m.View()
	m.Update(m.dup.run())
	press('a')
	if v := m.View().Content; !strings.Contains(v, "✓ copie de a.mkv") {
		t.Fatal(v)
	}
	press('d')
	if m.dlg.kind != dConfirm {
		t.Fatal("confirmation attendue")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(m.waitJob()())
	want(t, a, big("a"))
	gone(t, b)
	if filepath.Dir(m.undo[0].Pairs[0].To) != d+"/films" {
		t.Fatal(m.undo)
	}
}
