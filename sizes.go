package main

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"
)

// Taille des dossiers, calculée en arrière-plan pour ceux du panneau affiché,
// un dossier à la fois par panneau. Les résultats sont gardés en mémoire.

const sizeTTL = 30 * time.Second // au-delà, recalculé quand on revient dans le dossier

type dirSize struct {
	Size    int64
	Partial bool // une partie du contenu n'est pas lisible
	stale   bool // affichable, mais à recalculer
	at      time.Time
	mtime   time.Time
}

type Sizes struct {
	off  bool
	m    map[string]dirSize
	scan [2]struct {
		cancel context.CancelFunc // nil : aucun calcul en cours
		path   string
		id     int
	}
	id int
}

type dirSizeMsg struct {
	side, id int
	path     string
	res      dirSize
}

func newSizes() *Sizes { return &Sizes{m: map[string]dirSize{}} }

func (z *Sizes) get(p string) (dirSize, bool) {
	r, ok := z.m[p]
	return r, ok && !z.off
}

func measurable(e Entry) bool { return e.Dir && !e.Link }

// next lance le calcul du prochain dossier du panneau sans taille à jour,
// en commençant par ceux visibles à l'écran.
func (z *Sizes) next(side int, p *Panel) tea.Cmd {
	s := &z.scan[side]
	if z.off || s.cancel != nil {
		return nil
	}
	n := len(p.View)
	for i := range n {
		e := p.View[(p.Top+i)%n]
		path := filepath.Join(p.Path, e.Name)
		if r, ok := z.m[path]; !measurable(e) || ok && !r.stale && r.mtime.Equal(e.Mtime) {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		z.id++
		id := z.id
		s.cancel, s.path, s.id = cancel, path, id
		return func() tea.Msg {
			r := measure(ctx, path)
			r.mtime = e.Mtime
			return dirSizeMsg{side, id, path, r}
		}
	}
	return nil
}

func (z *Sizes) stop(side int) {
	if s := &z.scan[side]; s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// done range un résultat ; faux si ce calcul avait été abandonné.
func (z *Sizes) done(m dirSizeMsg) bool {
	s := &z.scan[m.side]
	if s.cancel == nil || s.id != m.id {
		return false
	}
	z.stop(m.side)
	z.m[m.path] = m.res
	return true
}

// expire marque les tailles anciennes à recalculer.
func (z *Sizes) expire(age time.Duration) {
	for p, r := range z.m {
		if time.Since(r.at) >= age {
			r.stale = true
			z.m[p] = r
		}
	}
}

// touch invalide les dossiers qui contiennent p, et oublie p et son contenu.
func (z *Sizes) touch(paths ...string) {
	for _, p := range paths {
		for q, r := range z.m {
			if q == p || strings.HasPrefix(q, withSlash(p)) {
				delete(z.m, q)
			} else if strings.HasPrefix(p, withSlash(q)) {
				r.stale = true
				z.m[q] = r
			}
		}
	}
}

// measure additionne la taille des fichiers de root sans changer de disque
// ni suivre les liens.
func measure(ctx context.Context, root string) dirSize {
	r := dirSize{}
	var st unix.Statfs_t
	if unix.Statfs(root, &st) == nil && st.Blocks == 0 {
		r.at = time.Now() // /proc, /sys... : tailles fictives
		return r
	}
	dev, _ := ldevOf(root)
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			r.Partial = true
			return nil
		}
		fi, e := d.Info()
		if e != nil {
			return nil // disparu entre-temps
		}
		if s, ok := fi.Sys().(*syscall.Stat_t); d.IsDir() && ok && uint64(s.Dev) != dev {
			return filepath.SkipDir
		}
		if fi.Mode().IsRegular() {
			r.Size += fi.Size()
		}
		return nil
	})
	r.at = time.Now()
	return r
}

// text est la taille affichée dans la liste.
func (z *Sizes) text(path string, e Entry) string {
	if !e.Dir {
		return human(e.Size)
	}
	if e.Link || z.off {
		return ""
	}
	r, ok := z.m[path]
	switch {
	case !ok:
		return "…"
	case r.Partial:
		return "≥" + human(r.Size)
	}
	return human(r.Size)
}

// sum additionne des éléments ; exact est faux s'il manque des tailles.
func (z *Sizes) sum(items map[string]Entry) (size int64, exact bool) {
	exact = true
	for p, e := range items {
		if !e.Dir {
			size += e.Size
		} else if !e.Link {
			r, ok := z.get(p)
			size += r.Size
			exact = exact && ok && !r.Partial
		}
	}
	return
}
