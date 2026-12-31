package main

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Opérations en arrière-plan : chaque copie, ou déplacement entre disques, est
// faite par un filou séparé, détaché du terminal. Il survit donc à la fermeture
// de l'écran et à une coupure SSH. Tout passe par des fichiers, dans
// ~/.local/state/filou/jobs :
//
//	<id>.lock    verrouillé tant que l'opération attend ou travaille
//	<id>.job     ce qu'il faut faire (bgSpec)
//	<id>.state   l'avancement, puis le résultat (bgState)
//	<id>.cancel  présent si on demande l'interruption
//	<id>.seen    présent une fois le résultat vu par l'utilisateur
//
// Les id sont dans l'ordre de création. Le format est gob et non JSON, qui
// abîmerait les noms de fichiers non UTF-8.

const (
	bgTick  = 200 * time.Millisecond
	bgSave  = 500 * time.Millisecond
	bgGrace = 5 * time.Second // laisser au processus le temps de démarrer
	bgKeep  = 24 * time.Hour  // un autre filou ouvert peut encore lire le résultat
)

type bgSpec struct {
	Kind    Kind
	Sources []string
	Dest    string
	Policy  Policy
	Undo    *Undo
}

type bgState struct {
	St      Status
	Restore []Pair
	Denied  []string
	Part    string // copie partielle en cours, à effacer après un arrêt brutal
}

func jobsDir() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(h, ".local", "state")
	}
	return filepath.Join(base, "filou", "jobs"), nil
}

// writeGob remplace le fichier d'un coup : un lecteur ne voit jamais un
// contenu incomplet.
func writeGob(p string, v any) error {
	f, err := os.OpenFile(p+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = gob.NewEncoder(f).Encode(v)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(p+".tmp", p)
	}
	if err != nil {
		os.Remove(p + ".tmp")
	}
	return err
}

func readGob(p string, v any) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return gob.NewDecoder(f).Decode(v)
}

func touchFile(p string) error { return os.WriteFile(p, nil, 0o600) }

// bgAlive dit si le processus chargé de l'opération existe encore.
func bgAlive(base string) bool {
	f, err := os.Open(base + ".lock")
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB), unix.EWOULDBLOCK)
}

// detach confie j à un processus séparé.
func (j *Job) detach() (err error) {
	dir, err := jobsDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	base := filepath.Join(dir, fmt.Sprintf("%020d-%08x", time.Now().UnixNano(), rand.Uint32()))
	lock, err := os.OpenFile(base+".lock", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	defer func() {
		if err != nil {
			bgForget(base)
		}
	}()
	// Le verrou est pris ici et transmis ouvert au processus : il n'y a aucun
	// instant où l'opération paraît abandonnée.
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if err := writeGob(base+".job", bgSpec{j.Kind, j.Sources, j.Dest, j.Policy, j.undo}); err != nil {
		return err
	}
	// /proc/self/exe reste valable si filou est mis à jour entre-temps.
	c := exec.Command("/proc/self/exe", "--worker", base)
	c.Dir = "/" // ne pas retenir un disque à démonter
	c.ExtraFiles = []*os.File{lock}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	j.bg = base
	return nil
}

func bgForget(base string) {
	for _, x := range []string{".job", ".state", ".cancel", ".seen", ".lock"} {
		os.Remove(base + x)
	}
}

func bgList(dir string) (bases []string) {
	ents, _ := os.ReadDir(dir) // triés par nom, donc par ancienneté
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), ".job"); ok {
			bases = append(bases, filepath.Join(dir, n))
		}
	}
	return
}

// runWorker est le processus détaché.
func runWorker(base string) error {
	lock := os.NewFile(3, "lock")
	if lock == nil {
		return errors.New("--worker est réservé à filou lui-même")
	}
	defer lock.Close()
	unix.CloseOnExec(3)
	if err := unix.Flock(3, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.New("--worker est réservé à filou lui-même")
	}
	var sp bgSpec
	if err := readGob(base+".job", &sp); err != nil {
		return err
	}
	j := &Job{Kind: sp.Kind, Sources: sp.Sources, Dest: sp.Dest, Policy: sp.Policy, undo: sp.Undo}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	defer j.cancel()

	// Arrêt de la machine : s'interrompre proprement.
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() { <-term; j.cancel() }()
	go func() {
		for !exists(base + ".cancel") {
			time.Sleep(bgTick)
		}
		j.cancel()
	}()

	// Une seule opération à la fois, dans l'ordre des demandes.
	for _, b := range bgList(filepath.Dir(base)) {
		for b < base && bgAlive(b) && j.ctx.Err() == nil {
			time.Sleep(bgTick)
		}
	}
	end := make(chan struct{})
	go func() { j.run(); close(end) }()
	for {
		select {
		case <-time.After(bgSave):
			_ = writeGob(base+".state", j.snapshot())
		case <-end:
			// Le résultat compte plus que l'avancement : insister si le
			// disque est plein pour un moment.
			var err error
			for range 20 {
				if err = writeGob(base+".state", j.snapshot()); err == nil {
					break
				}
				time.Sleep(bgSave)
			}
			return err
		}
	}
}

func (j *Job) snapshot() bgState {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := bgState{St: j.st, Part: j.part}
	s.St.Errors = append([]string(nil), j.st.Errors...)
	s.Restore = append([]Pair(nil), j.restore...)
	s.Denied = append([]string(nil), j.denied...)
	return s
}

func (j *Job) apply(s bgState) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.st, j.restore, j.denied, j.part = s.St, s.Restore, s.Denied, s.Part
}

// refresh relit l'avancement ; vrai quand l'opération est finie.
func (j *Job) refresh() bool {
	alive := bgAlive(j.bg) // avant de lire : le résultat est écrit avant la fin
	var s bgState
	err := readGob(j.bg+".state", &s)
	if err == nil {
		j.apply(s)
	}
	if s.St.Finished {
		return true
	}
	if fi, e := os.Stat(j.bg + ".job"); alive || (e == nil && time.Since(fi.ModTime()) < bgGrace) {
		return false
	}
	// Processus tué ou machine éteinte.
	if ok, _ := filepath.Match(".filou-*.part", filepath.Base(s.Part)); ok {
		os.Remove(s.Part)
	}
	j.set(func(st *Status) {
		st.Running, st.Finished, st.Cancelled = false, true, true
		st.Errors = append(st.Errors, "Arrêt brutal avant la fin (machine éteinte ou processus tué). Relance la même opération en ignorant les doublons pour la terminer.")
	})
	return true
}

func (q *Jobs) follow(j *Job) {
	go func() {
		for !j.refresh() {
			time.Sleep(bgTick)
		}
		q.done <- j
	}()
}

// adopt reprend le suivi des opérations lancées par un filou précédent.
func (m *Model) adopt() {
	dir, err := jobsDir()
	if err != nil {
		return
	}
	for _, b := range bgList(dir) {
		if fi, err := os.Stat(b + ".seen"); err == nil {
			if time.Since(fi.ModTime()) > bgKeep && !bgAlive(b) {
				bgForget(b)
			}
			continue
		}
		var sp bgSpec
		if readGob(b+".job", &sp) != nil {
			continue
		}
		j := &Job{Kind: sp.Kind, Sources: sp.Sources, Dest: sp.Dest, Policy: sp.Policy, undo: sp.Undo, bg: b}
		j.away = j.refresh()
		if j.away {
			m.finish(j)
			continue
		}
		m.jobs = append(m.jobs, j)
		m.q.follow(j)
	}
	m.ticking = len(m.jobs) > 0
}

// markSeen est appelé quand une touche est pressée. Sans ça, un filou resté
// ouvert derrière une connexion coupée ferait croire que le résultat a été lu.
func (m *Model) markSeen() {
	for _, b := range m.unseen {
		_ = touchFile(b + ".seen")
	}
	m.unseen = nil
}
