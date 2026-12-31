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
}

// Un seul fichier vu par deux chemins, là où les numéros ne sont pas fiables.
func TestDupsAlias(t *testing.T) {
	old := trueInodes
	trueInodes = func(string) bool { return false }
	defer func() { trueInodes = old }()
	d := t.TempDir()
	a := put(t, d+"/vrai/a", big("a"))
	os.Symlink(d+"/vrai", d+"/vue")
	fi, _ := os.Stat(a)
	mk := func(p string, mark bool) *dupFile {
		return &dupFile{Path: p, Size: fi.Size(), Mtime: fi.ModTime(), Mark: mark}
	}
	s := &DupSearch{Groups: []dupGroup{{mk(d+"/vue/a", false), mk(a, true)}}}
	st := do(&Job{Kind: KDelete, Sources: []string{a}, guard: s.guard()})
	if len(st.Errors) != 1 || !strings.Contains(st.Errors[0], "même fichier") {
		t.Fatal(st.Errors)
	}
	want(t, a, big("a"))
	noParts(t, d)
	if fatal, err := probe(a, d+"/vue/a"); fatal || err != errSameFile {
		t.Fatal(fatal, err)
	}
	want(t, a, big("a"))
	// Avec un vrai second exemplaire, la suppression est permise.
	b := put(t, d+"/b"+strings.Repeat("é", 120), big("a"))
	if fatal, err := probe(b, a); fatal || err != nil { // nom très long
		t.Fatal(err)
	}
	os.Chtimes(b, fi.ModTime(), fi.ModTime())
	s.Groups[0] = append(s.Groups[0], mk(b, false))
	clear(t, do(&Job{Kind: KDelete, Sources: []string{a}, guard: s.guard()}))
	gone(t, a)
	want(t, b, big("a"))
}

// Un dossier remplacé par un lien après la recherche, sur un disque local.
func TestDupsSwapped(t *testing.T) {
	d := t.TempDir()
	a, b := put(t, d+"/A/film", big("a")), put(t, d+"/B/film", big("a"))
	fi, _ := os.Stat(b)
	os.Chtimes(a, fi.ModTime(), fi.ModTime())
	s := search(false, d)
	s.markAll()
	src, _ := s.marked()
	os.RemoveAll(d + "/A")
	os.Symlink(d+"/B", d+"/A")
	if st := do(&Job{Kind: KDelete, Sources: src, guard: s.guard()}); len(st.Errors) != 1 {
		t.Fatal("suppression du seul exemplaire")
	}
	want(t, b, big("a"))
}

func TestDupsRoots(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/x/1", big("a"))
	put(t, d+"/x/2", big("a"))
	os.Symlink(d+"/x", d+"/lien")
	m := newModel(d, d)
	m.sel.add(d+"/lien", Entry{Name: "lien", Dir: true, Link: true})
	m.dups()
	first := m.dup
	m.Update(first.run())
	if len(first.Groups) != 1 {
		t.Fatal("lien coché non suivi")
	}
	for _, p := range []string{d, d + "/x", d + "/lien"} {
		m.p[0].Path = p
		if m.dups(); m.dup != first {
			t.Fatal("résultats perdus depuis " + p)
		}
	}
	if m.dupKey("r"); m.dup == first || m.dup.Roots[0] != d+"/lien" {
		t.Fatal(m.dup.Roots)
	}
	// Le dossier coché a disparu.
	m.dup = nil
	m.sel = Selection{d + "/parti": Entry{Name: "parti", Dir: true}}
	m.dups()
	m.View()
	if m.dup.Roots[0] != m.cur().Path {
		t.Fatal(m.dup.Roots)
	}
}

func TestDupsTrash(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/u/share/Trash/files/film", big("a"))
	put(t, d+"/u/share/Trash/info/film.trashinfo", "x")
	put(t, d+"/film (2)", big("a"))
	if s := search(true, d); len(s.Groups) != 0 {
		t.Fatal("corbeille fouillée")
	}
}

func TestDupsNoAdminRetry(t *testing.T) {
	j := &Job{Kind: KDelete, Sources: []string{"/x"}, guard: func(string) error { return os.ErrPermission }}
	if st := do(j); len(st.Errors) != 1 || len(j.denied) != 0 {
		t.Fatal(st.Errors, j.denied)
	}
}

func TestDupsOtherFolder(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/x/1", big("a"))
	put(t, d+"/x/s/2", big("a"))
	m := newModel(d+"/x", d)
	m.dups()
	first := m.dup
	m.Update(first.run())
	m.p[0].Path = d + "/x/s"
	if m.dups(); m.dup != first {
		t.Fatal("les résultats devaient être rouverts")
	}
	m.p[0].Path = d + "/xy"
	if m.dups(); m.dup == first {
		t.Fatal("nouvelle recherche attendue")
	}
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
