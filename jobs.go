package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type Kind int

const (
	KCopy Kind = iota
	KMove
	KTrash
	KDelete
	KUndo
)

var verbs = map[Kind][2]string{
	KCopy:   {"Copie", "copié"},
	KMove:   {"Déplacement", "déplacé"},
	KTrash:  {"Mise à la corbeille", "mis à la corbeille"},
	KDelete: {"Suppression", "supprimé"},
	KUndo:   {"Annulation", "remis en place"},
}

// Undo décrit comment revenir en arrière.
type Undo struct {
	Label  string
	Pairs  []Pair // From = emplacement actuel, To = emplacement d'origine
	Rename bool
	Trash  bool
}

type Job struct {
	Kind    Kind
	Sources []string
	Dest    string
	Policy  Policy
	undo    *Undo
	bg      string             // opération en arrière-plan : chemin de ses fichiers
	guard   func(string) error // vérification avant de supprimer un élément
	away    bool               // finie pendant que filou était fermé

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	st      Status
	restore []Pair
	part    string   // copie partielle en cours
	perm    bool     // un droit manquait pour l'élément en cours
	denied  []string // éléments à reprendre en administrateur
}

// noteDenied retient src si un droit a manqué en le traitant.
func (j *Job) noteDenied(src string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	// Pas avec guard : le mode administrateur referait l'opération sans vérifier.
	if j.perm && j.guard == nil {
		j.denied = append(j.denied, src)
		j.perm = false
	}
}

func (j *Job) moved(p Pair) { j.mu.Lock(); j.restore = append(j.restore, p); j.mu.Unlock() }

type Status struct {
	Running, Finished, Cancelled bool
	Bytes, Total                 int64
	Items, Skipped               int
	File                         string
	Errors                       []string
	Start                        time.Time
}

func (j *Job) Status() Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.st
}

func (j *Job) set(f func(*Status)) { j.mu.Lock(); f(&j.st); j.mu.Unlock() }

func (j *Job) fail(p string, err error) {
	if denied(err) {
		j.mu.Lock()
		j.perm = true
		j.mu.Unlock()
	}
	j.set(func(s *Status) { s.Errors = append(s.Errors, clean(p)+" : "+clean(frErr(err))) })
}

// Jobs exécute les opérations dans l'ordre, sur deux files : les transferts
// de données d'un côté, les opérations instantanées de l'autre. Les transferts
// se font en arrière-plan (background.go) ; heavy ne sert que si c'est
// impossible.
type Jobs struct {
	heavy, quick chan *Job
	done         chan *Job
	wg           sync.WaitGroup
}

func NewJobs() *Jobs {
	q := &Jobs{heavy: make(chan *Job, 1024), quick: make(chan *Job, 1024), done: make(chan *Job, 2048)}
	for _, c := range []chan *Job{q.heavy, q.quick} {
		go func() {
			for j := range c {
				j.run()
				q.done <- j
				q.wg.Done()
			}
		}()
	}
	return q
}

// Add lance j. Une erreur signale que le transfert se fait, mais dans ce
// processus : il s'arrêtera avec lui.
func (q *Jobs) Add(j *Job) error {
	c, err := q.quick, error(nil)
	if j.isHeavy() {
		if err = j.detach(); err == nil {
			q.follow(j)
			return nil
		}
		c = q.heavy
	}
	j.ctx, j.cancel = context.WithCancel(context.Background())
	q.wg.Add(1)
	c <- j
	return err
}

// stop demande l'interruption.
func (j *Job) stop() error {
	if j.bg != "" {
		return touchFile(j.bg + ".cancel")
	}
	j.cancel()
	return nil
}

func (j *Job) isHeavy() bool {
	switch j.Kind {
	case KCopy:
		return true
	case KMove:
		for _, s := range j.Sources {
			if j.crosses(s) {
				return true
			}
		}
	case KUndo:
		for _, p := range j.undo.Pairs {
			if crosses(p.From, filepath.Dir(p.To)) {
				return true
			}
		}
	}
	return false
}

func (j *Job) crosses(src string) bool { return crosses(src, j.Dest) }

// crosses dit si déplacer src dans dir demande une copie : autre disque, ou
// même disque monté à deux endroits.
func crosses(src, dir string) bool {
	a, e1 := ldevOf(src)
	b, e2 := devOf(dir)
	if e1 != nil || e2 != nil || a != b {
		return e1 == nil && e2 == nil
	}
	var x, y unix.Statx_t
	e1 = unix.Statx(unix.AT_FDCWD, src, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &x)
	e2 = unix.Statx(unix.AT_FDCWD, dir, 0, unix.STATX_MNT_ID, &y)
	return e1 == nil && e2 == nil && x.Mask&y.Mask&unix.STATX_MNT_ID != 0 && x.Mnt_id != y.Mnt_id
}

func (j *Job) op() *Op {
	return &Op{
		ctx: j.ctx, policy: j.Policy,
		onBytes: func(n int64) { j.set(func(s *Status) { s.Bytes += n }) },
		onTotal: func(n int64) { j.set(func(s *Status) { s.Total += n }) },
		onFile:  func(p string) { j.set(func(s *Status) { s.File = filepath.Base(p) }) },
		onPart:  func(p string) { j.mu.Lock(); j.part = p; j.mu.Unlock() },
		onSkip:  func(string) { j.set(func(s *Status) { s.Skipped++ }) },
		onError: j.fail,
	}
}

func (j *Job) run() {
	defer j.cancel()
	j.set(func(s *Status) { s.Running, s.Start = true, time.Now() })
	defer j.set(func(s *Status) {
		s.Running, s.Finished = false, true
		s.Cancelled = j.ctx.Err() != nil
	})
	item := func() { j.set(func(s *Status) { s.Items++ }) }
	op := j.op()

	switch j.Kind {
	case KCopy, KMove:
		counted := make([]bool, len(j.Sources))
		for i, s := range j.Sources {
			if j.Kind == KCopy || j.crosses(s) {
				n, _ := treeSize(j.ctx, s)
				op.onTotal(n)
				counted[i] = true
			}
		}
		seen := map[string]bool{}
		for i, s := range j.Sources {
			if j.ctx.Err() != nil {
				return
			}
			// Deux éléments choisis portant le même nom : « Remplacer » ne doit
			// jamais écraser le premier avec le second.
			key := strings.ToLower(filepath.Base(s))
			op.policy = j.Policy
			if seen[key] && j.Policy == Overwrite {
				op.policy = KeepBoth
			}
			seen[key] = true
			before := j.Status()
			if to := op.Transfer(s, j.Dest, j.Kind == KMove, counted[i]); to != "" {
				j.moved(Pair{to, s})
			}
			j.noteDenied(s)
			after := j.Status()
			if j.ctx.Err() == nil && len(after.Errors) == len(before.Errors) && after.Skipped == before.Skipped {
				item()
			}
		}
	case KTrash, KDelete:
		for _, s := range j.Sources {
			if j.ctx.Err() != nil {
				return
			}
			op.onFile(s)
			var err error
			if j.guard != nil {
				err = j.guard(s)
			}
			if err != nil {
				// laissé en place
			} else if j.Kind == KTrash {
				var to string
				if to, err = Trash(s); err == nil {
					j.moved(Pair{to, s})
				}
			} else {
				err = Delete(s)
			}
			if err != nil {
				j.fail(s, err)
				j.noteDenied(s)
			} else {
				item()
			}
		}
	case KUndo:
		if j.undo.Rename {
			if err := RenameBatch(j.undo.Pairs); err != nil {
				j.fail("Annulation", err)
			} else {
				j.set(func(s *Status) { s.Items = len(j.undo.Pairs) })
			}
			return
		}
		for _, p := range j.undo.Pairs {
			if j.ctx.Err() != nil {
				return
			}
			if exists(p.To) {
				j.fail(p.To, fmt.Errorf("existe à nouveau, laissé dans %s", filepath.Dir(p.From)))
				continue
			}
			if op.move(p.From, p.To, false) {
				if j.undo.Trash {
					os.Remove(infoPath(p.From))
				}
				item()
			}
		}
	}
}
