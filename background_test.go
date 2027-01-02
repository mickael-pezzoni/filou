package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"
)

// Les opérations en arrière-plan relancent le programme en cours, ici les tests.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "--worker" {
		if err := runWorker(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// Sous macOS, /var est un lien : partir du vrai chemin.
	if d, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		os.Setenv("TMPDIR", d)
	}
	os.Exit(m.Run())
}

func finished(t *testing.T, q *Jobs) *Job {
	t.Helper()
	select {
	case j := <-q.done:
		return j
	case <-time.After(20 * time.Second):
		t.Fatal("opération jamais finie")
		return nil
	}
}

// blockQueue simule une opération plus ancienne, encore en cours.
func blockQueue(t *testing.T) (base string, release func()) {
	t.Helper()
	dir, _ := jobsDir()
	os.MkdirAll(dir, 0o700)
	base = filepath.Join(dir, "0-avant")
	f, err := os.Create(base + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	unix.Flock(int(f.Fd()), unix.LOCK_EX)
	if err := writeGob(base+".job", bgSpec{Kind: KCopy, Sources: []string{"/x"}, Dest: "/y"}); err != nil {
		t.Fatal(err)
	}
	return base, func() { f.Close() }
}

func TestBackgroundMove(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, d := t.TempDir(), otherDisk(t)
	// Nom en latin-1 : il doit traverser les fichiers d'échange intact.
	name := "\xe9t\xe9.mkv"
	if runtime.GOOS == "darwin" { // noms UTF-8 obligatoires
		name = "été.mkv"
	}
	f := put(t, s+"/"+name, "film")
	base, release := blockQueue(t)

	// Un premier filou lance le déplacement puis disparaît.
	m := newModel(s, d)
	m.start(&Job{Kind: KMove, Sources: []string{f}, Dest: d})
	if m.jobs[0].bg == "" || len(m.local()) != 0 {
		t.Fatal("pas en arrière-plan")
	}
	time.Sleep(3 * bgTick)
	want(t, f, "film") // attend son tour

	// Un second retrouve l'opération en cours.
	m2 := newModel(s, d)
	m2.adopt()
	if len(m2.jobs) != 2 || !m2.ticking {
		t.Fatalf("%d opérations reprises", len(m2.jobs))
	}
	release()
	bgForget(base)
	j := finished(t, m.q)
	clear(t, j.Status())
	gone(t, f)
	to := d + "/" + name
	want(t, to, "film")

	// Fini pendant une absence : signalé et annulable, jusqu'à ce qu'une
	// touche montre que quelqu'un l'a lu.
	for range 2 {
		m = newModel(s, d)
		m.adopt()
		if len(m.jobs) != 0 || len(m.undo) != 1 || !strings.Contains(m.status, "en ton absence") {
			t.Fatalf("%d, %d, %q", len(m.jobs), len(m.undo), m.status)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	u := m.undo[0]
	m = newModel(s, d)
	m.adopt()
	if m.status != "" || len(m.undo) != 0 {
		t.Fatal("signalé deux fois")
	}
	m.start(&Job{Kind: KUndo, undo: u})
	j = finished(t, m.q)
	clear(t, j.Status())
	if j.bg == "" {
		t.Fatal("annulation entre disques pas en arrière-plan")
	}
	want(t, f, "film")
}

func TestBackgroundCancel(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, d := t.TempDir(), t.TempDir()
	f := put(t, s+"/a", "a")
	_, release := blockQueue(t)
	defer release()
	m := newModel(s, d)
	m.start(&Job{Kind: KCopy, Sources: []string{f}, Dest: d})
	if err := m.cancelAll(); err != nil {
		t.Fatal(err)
	}
	if st := finished(t, m.q).Status(); !st.Cancelled {
		t.Fatalf("%+v", st)
	}
	gone(t, d+"/a")
}

func TestBackgroundKilled(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d := t.TempDir()
	part := put(t, d+"/.filou-0123abcd.part", "moitié")
	base, release := blockQueue(t)
	if err := writeGob(base+".state", bgState{St: Status{Running: true}, Part: part}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(base+".job", old, old)
	j := &Job{bg: base}
	if j.refresh() || !exists(part) {
		t.Fatal("déclarée morte alors qu'elle tourne")
	}
	release()
	m := newModel(d, d)
	m.adopt()
	if !m.bad || len(m.errs) != 1 || len(m.jobs) != 0 {
		t.Fatalf("%q %v", m.status, m.errs)
	}
	gone(t, part)
}

func TestBackgroundUnavailable(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", put(t, t.TempDir()+"/fichier", ""))
	s, d := t.TempDir(), t.TempDir()
	m := newModel(s, d)
	m.start(&Job{Kind: KCopy, Sources: []string{put(t, s+"/a", "a")}, Dest: d})
	if !m.bad || len(m.local()) != 1 {
		t.Fatal(m.status)
	}
	clear(t, finished(t, m.q).Status())
	want(t, d+"/a", "a")
}
