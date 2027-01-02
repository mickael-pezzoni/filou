package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, p, body string) string {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	return p
}

func want(t *testing.T, p, body string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil || string(b) != body {
		t.Fatalf("%s = %q, %v ; attendu %q", p, b, err, body)
	}
}

func gone(t *testing.T, p string) {
	t.Helper()
	if exists(p) {
		t.Fatalf("%s existe encore", p)
	}
}

// otherRoot est la racine d'un second disque. macOS n'a pas /dev/shm : la CI y
// monte une image disque, donnée par FILOU_AUTRE_DISQUE.
func otherRoot() string {
	if d := os.Getenv("FILOU_AUTRE_DISQUE"); d != "" {
		return d
	}
	return "/dev/shm"
}

// otherDisk renvoie un dossier sur un autre système de fichiers.
func otherDisk(t *testing.T) string {
	d, err := os.MkdirTemp(otherRoot(), "filou")
	if err != nil {
		if os.Getenv("FILOU_AUTRE_DISQUE") != "" {
			t.Fatal(err) // demandé exprès : ne pas sauter le test en silence
		}
		t.Skip("pas de second disque")
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	a, _ := devOf(d)
	if b, _ := devOf(t.TempDir()); a == b {
		if os.Getenv("FILOU_AUTRE_DISQUE") != "" {
			t.Fatal("FILOU_AUTRE_DISQUE est sur le même disque")
		}
		t.Skip("même disque")
	}
	return d
}

func do(j *Job) Status {
	j.ctx, j.cancel = context.WithCancel(context.Background())
	j.run()
	return j.Status()
}

func clear(t *testing.T, st Status) {
	t.Helper()
	if len(st.Errors) > 0 {
		t.Fatal(st.Errors)
	}
}

func noParts(t *testing.T, dir string) {
	t.Helper()
	filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error {
		if strings.Contains(p, ".filou-") {
			t.Errorf("reste %s", p)
		}
		return nil
	})
}

func TestTransferBothDisks(t *testing.T) {
	for name, dst := range map[string]string{"même disque": t.TempDir(), "autre disque": otherDisk(t)} {
		for _, k := range []Kind{KCopy, KMove} {
			t.Run(name+verbs[k][0], func(t *testing.T) {
				d := filepath.Join(dst, verbs[k][0])
				os.Mkdir(d, 0o755)
				s := t.TempDir()
				old := time.Now().Add(-1000 * time.Hour).Truncate(time.Second)
				a := put(t, s+"/dir/sub/a.mkv", "aaa")
				os.Chtimes(a, old, old)
				b := put(t, s+"/b.mkv", strings.Repeat("b", 1000))
				os.Symlink("nulle-part", s+"/dir/lien")
				os.Chmod(s+"/dir/sub", 0o750)
				j := &Job{Kind: k, Sources: []string{s + "/dir", b}, Dest: d}
				st := do(j)
				clear(t, st)
				if st.Items != 2 {
					t.Fatal(st.Items)
				}
				want(t, d+"/dir/sub/a.mkv", "aaa")
				fi, _ := os.Stat(d + "/dir/sub/a.mkv")
				if !fi.ModTime().Equal(old) || fi.Mode().Perm() != 0o640 {
					t.Fatal("métadonnées perdues", fi.ModTime(), fi.Mode())
				}
				if l, _ := os.Readlink(d + "/dir/lien"); l != "nulle-part" {
					t.Fatal("lien", l)
				}
				noParts(t, d)
				if k == KCopy {
					want(t, a, "aaa")
					return
				}
				gone(t, s+"/dir")
				gone(t, b)
				clear(t, do(&Job{Kind: KUndo, undo: &Undo{Pairs: j.restore}}))
				want(t, a, "aaa")
				gone(t, d+"/dir")
			})
		}
	}
}

func TestConflicts(t *testing.T) {
	for name, base := range map[string]string{"même disque": t.TempDir(), "autre disque": otherDisk(t)} {
		for _, k := range []Kind{KCopy, KMove} {
			for _, pol := range []Policy{Skip, Overwrite, KeepBoth} {
				t.Run(name, func(t *testing.T) {
					s := t.TempDir()
					d, _ := os.MkdirTemp(base, "d")
					put(t, s+"/dir/x.mkv", "neuf")
					put(t, s+"/dir/y.mkv", "y")
					put(t, d+"/dir/x.mkv", "vieux")
					put(t, d+"/dir/z.mkv", "z")
					st := do(&Job{Kind: k, Sources: []string{s + "/dir"}, Dest: d, Policy: pol})
					clear(t, st)
					want(t, d+"/dir/z.mkv", "z")
					switch pol {
					case Skip:
						want(t, d+"/dir/x.mkv", "vieux")
						want(t, s+"/dir/x.mkv", "neuf") // jamais perdu
						want(t, d+"/dir/y.mkv", "y")
						if st.Skipped != 1 {
							t.Fatal(st.Skipped)
						}
					case Overwrite:
						want(t, d+"/dir/x.mkv", "neuf")
						if k == KMove {
							gone(t, s+"/dir")
						}
					case KeepBoth:
						want(t, d+"/dir/x.mkv", "vieux")
						want(t, d+"/dir (2)/x.mkv", "neuf")
					}
					noParts(t, d)
				})
			}
		}
	}
}

func TestDangers(t *testing.T) {
	s := t.TempDir()
	f := put(t, s+"/dir/f", "f")
	os.Mkdir(s+"/dir/in", 0o755)
	os.Symlink(s+"/dir", s+"/alias")
	for _, k := range []Kind{KCopy, KMove} {
		for _, dst := range []string{s + "/dir/in", s + "/dir", s + "/alias/in"} {
			if st := do(&Job{Kind: k, Sources: []string{s + "/dir"}, Dest: dst, Policy: Overwrite}); len(st.Errors) == 0 {
				t.Fatal("dossier dans lui-même accepté", dst)
			}
		}
		// même fichier vu à travers un lien
		if st := do(&Job{Kind: k, Sources: []string{f}, Dest: s + "/alias", Policy: Overwrite}); len(st.Errors) == 0 {
			t.Fatal("écrasement sur soi-même accepté")
		}
		// fichier contre dossier
		put(t, s+"/t/f/garde", "g")
		if st := do(&Job{Kind: k, Sources: []string{f}, Dest: s + "/t", Policy: Overwrite}); len(st.Errors) == 0 {
			t.Fatal("dossier remplacé par un fichier")
		}
		want(t, s+"/t/f/garde", "g")
	}
	want(t, f, "f")
	// supprimer un lien ne touche pas sa cible
	if err := Delete(s + "/alias"); err != nil {
		t.Fatal(err)
	}
	want(t, f, "f")
	if Delete(otherRoot()) == nil {
		t.Fatal("point de montage supprimé")
	}
}

func TestCancelKeepsSource(t *testing.T) {
	s, d := t.TempDir(), otherDisk(t)
	f := s + "/gros"
	if err := os.WriteFile(f, make([]byte, 40<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	j := &Job{Kind: KMove, Sources: []string{f}, Dest: d}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	op := j.op()
	op.onBytes = func(int64) { j.cancel() }
	op.Transfer(f, d, true, true)
	if fi, err := os.Stat(f); err != nil || fi.Size() != 40<<20 {
		t.Fatal("source perdue")
	}
	gone(t, d+"/gros")
	noParts(t, d)
}

func TestTrashAndRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", home)
	for name, dir := range map[string]string{"perso": t.TempDir(), "autre disque": otherDisk(t)} {
		t.Run(name, func(t *testing.T) {
			a, b := put(t, dir+"/1/é 100%.mkv", "un"), put(t, dir+"/2/é 100%.mkv", "deux")
			j := &Job{Kind: KTrash, Sources: []string{a, b}}
			clear(t, do(j))
			gone(t, a)
			info := infoPath(j.restore[0].From)
			body, _ := os.ReadFile(info)
			if !strings.Contains(string(body), "%C3%A9%20100%25.mkv") {
				t.Fatal(string(body))
			}
			if name != "perso" {
				if strings.Contains(string(body), "Path=/") {
					t.Fatal("chemin relatif attendu", string(body))
				}
			}
			clear(t, do(&Job{Kind: KUndo, undo: &Undo{Pairs: j.restore, Trash: true}}))
			want(t, a, "un")
			want(t, b, "deux")
			gone(t, info)
			// suppression définitive depuis la corbeille
			to, err := Trash(a)
			if err != nil {
				t.Fatal(err)
			}
			if err := Delete(to); err != nil {
				t.Fatal(err)
			}
			gone(t, infoPath(to))
		})
	}
	trash := fmt.Sprintf("%s/.Trash-%d", otherRoot(), os.Getuid())
	for _, p := range []string{trash + "/files", trash + "/info", trash} {
		os.Remove(p)
	}
}

func TestRename(t *testing.T) {
	d := t.TempDir()
	a, b, c := put(t, d+"/a", "A"), put(t, d+"/b", "B"), put(t, d+"/c", "C")
	if err := RenameBatch([]Pair{{a, b}, {b, a}}); err != nil {
		t.Fatal(err)
	}
	want(t, a, "B")
	want(t, b, "A")
	if RenameBatch([]Pair{{a, d + "/n"}, {b, c}}) == nil {
		t.Fatal("écrasement accepté")
	}
	want(t, a, "B")
	want(t, c, "C")
	// échec au milieu : retour à l'état initial
	if RenameBatch([]Pair{{a, d + "/n"}, {b, d + "/absent/x"}}) == nil {
		t.Fatal("erreur attendue")
	}
	want(t, a, "B")
	gone(t, d+"/n")

	no := func(string) bool { return false }
	ps, err := PlanRename([]string{"/x/Mon.Film.2020.mkv", "/x/Autre.mkv"}, no, ".", " ", false)
	if err != nil || len(ps) != 1 || ps[0].To != "/x/Mon Film 2020.mkv" {
		t.Fatal(ps, err)
	}
	ps, err = PlanRename([]string{"/x/S1E2.srt"}, no, `S(\d)E(\d)`, "${1}x$2", true)
	if err != nil || ps[0].To != "/x/1x2.srt" {
		t.Fatal(ps, err)
	}
	ps, err = PlanRename([]string{"/x/q.mkv", "/x/w.mkv"}, no, "", "Ep {nn}", false)
	if err != nil || ps[1].To != "/x/Ep 02.mkv" {
		t.Fatal(ps, err)
	}
	if _, err = PlanRename([]string{"/x/a1", "/x/a2"}, no, `\d`, "", true); err == nil {
		t.Fatal("collision acceptée")
	}
	if _, err = PlanRename([]string{"/x/a"}, no, "a", "../b", false); err == nil {
		t.Fatal("« / » accepté")
	}
}

// Sur un disque qui ignore la casse, « film » et « Film » sont un seul élément.
func TestCase(t *testing.T) {
	d := t.TempDir()
	f := put(t, d+"/dir/film", "f")
	if !exists(d + "/DIR") {
		t.Skip("ce disque distingue la casse")
	}
	for _, p := range []Pair{{f, d + "/dir/Film"}, {d + "/dir", d + "/Dir"}} {
		if err := RenameBatch([]Pair{p}); err != nil {
			t.Fatal(err)
		}
	}
	if l, _ := filepath.Glob(d + "/*/*"); len(l) != 1 || l[0] != d+"/Dir/Film" {
		t.Fatal(l)
	}
	// Un autre fichier n'est pas écrasé, même si seule la casse diffère.
	b := put(t, d+"/Dir/b", "b")
	if RenameBatch([]Pair{{b, d + "/Dir/FILM"}}) == nil {
		t.Fatal("écrasement accepté")
	}
	want(t, d+"/Dir/Film", "f")
	// Un dossier écrit autrement reste le même dossier.
	os.Mkdir(d+"/Dir/in", 0o755)
	if checkInside(d+"/Dir", d+"/DIR/in") == nil {
		t.Fatal("dossier dans lui-même accepté")
	}
}

func TestMisc(t *testing.T) {
	if !natLess("film 2", "Film 10") || natLess("b", "A") || !natLess("a01", "a2") {
		t.Fatal("tri")
	}
	if s := clean("a\x1b[31mb\nc"); strings.ContainsAny(s, "\x1b\n") {
		t.Fatal(s)
	}
	for n, w := range map[int64]string{12: "12 o", 1500: "1,5 ko", 4_700_000_000: "4,7 Go", 999_999: "1,0 Mo"} {
		if human(n) != w {
			t.Fatal(human(n), w)
		}
	}
}

func TestSelection(t *testing.T) {
	s := Selection{}
	s.add("/a/d/x", Entry{Size: 1})
	s.add("/a/dd", Entry{Size: 1})
	s.add("/b/f", Entry{Size: 1000})
	if g := s.summary(newSizes()); g != "3 fichiers sélectionnés, 1,0 ko, dans 3 emplacements" {
		t.Fatal(g)
	}
	s.add("/a/d", Entry{Dir: true}) // absorbe /a/d/x mais pas /a/dd
	if len(s) != 3 || s.add("/a/d/x", Entry{}) || s.add("/a/d", Entry{}) {
		t.Fatal(s)
	}
	s.add("/l", Entry{Dir: true, Link: true})
	if !s.add("/l/x", Entry{}) {
		t.Fatal("un lien n'inclut pas son contenu")
	}
	if len(s.paths()) != 0 || len(s) != 0 {
		t.Fatal("éléments disparus conservés")
	}
}

// Deux fichiers différents du même nom, pris dans deux dossiers.
func TestSameNameFromTwoFolders(t *testing.T) {
	for _, base := range []string{t.TempDir(), otherDisk(t)} {
		for _, k := range []Kind{KCopy, KMove} {
			s := t.TempDir()
			d, _ := os.MkdirTemp(base, "d")
			a, b := put(t, s+"/1/film.mkv", "un"), put(t, s+"/2/film.mkv", "deux")
			put(t, d+"/film.mkv", "vieux")
			clear(t, do(&Job{Kind: k, Sources: []string{a, b}, Dest: d, Policy: Overwrite}))
			want(t, d+"/film.mkv", "un")
			want(t, d+"/film (2).mkv", "deux")
		}
	}
}

func TestDirSizes(t *testing.T) {
	d := t.TempDir()
	put(t, d+"/a/x", "12345")
	put(t, d+"/a/b/y", "123")
	os.Symlink("/", d+"/a/racine") // ne doit pas être suivi
	if r := measure(context.Background(), d+"/a"); r.Size != 8 || r.Partial {
		t.Fatal(r)
	}
	if r := measure(context.Background(), "/proc"); r.Size != 0 {
		t.Fatal("tailles fictives de /proc", r.Size)
	}
	z := newSizes()
	for _, p := range []string{"/a", "/a/b", "/a/bb", "/c"} {
		z.m[p] = dirSize{Size: 1}
	}
	z.touch("/a/b")
	if _, ok := z.m["/a/b"]; ok || !z.m["/a"].stale || z.m["/a/bb"].stale || z.m["/c"].stale {
		t.Fatal(z.m)
	}
	s := Selection{"/c": {Dir: true}, "/n": {Dir: true}, "/f": {Size: 4}}
	if g := s.summary(z); g != "1 fichier et 2 dossiers sélectionnés, au moins 5 o" {
		t.Fatal(g)
	}
}

func TestMask(t *testing.T) {
	no := func(string) bool { return false }
	src := []string{"/x/a.mkv", "/x/a.srt", "/x/b.mkv", "/x/c {n}.mkv"}
	for mask, w := range map[string]string{
		"Episodes  {n}":      "Episodes  1.mkv|Episodes  1.srt|Episodes  2.mkv|Episodes  3.mkv",
		"S01E{nn:9} - {nom}": "S01E09 - a.mkv|S01E09 - a.srt|S01E10 - b.mkv|S01E11 - c {n}.mkv",
	} {
		ps, err := PlanRename(src, no, "", mask, false)
		var got []string
		for _, p := range ps {
			got = append(got, filepath.Base(p.To))
		}
		if err != nil || strings.Join(got, "|") != w {
			t.Fatal(got, err)
		}
	}
	if _, err := PlanRename(src, no, "", "Episode", false); err == nil {
		t.Fatal("masque sans numéro accepté")
	}
}
