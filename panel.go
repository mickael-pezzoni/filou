package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

type Entry struct {
	Name  string
	Dir   bool // dossier, ou lien vers un dossier
	Link  bool
	Size  int64
	Mtime time.Time
}

type SortMode int

const (
	ByName SortMode = iota
	BySize
	ByDate
	ByExt
)

var sortNames = []string{"nom", "taille", "date", "type"}

type Panel struct {
	Path        string
	All, View   []Entry
	Marks       map[string]bool
	Cursor, Top int
	Filter      string
	Sort        SortMode
	Hidden      bool
	Free, Total uint64
	mtime       time.Time
	seq         int
	want        string // chemin en cours de chargement
}

type loadedMsg struct {
	side, seq int
	path      string
	focus     string
	ents      []Entry
	mtime     time.Time
	free, tot uint64
	err       error
}

// load lit un dossier hors de la boucle d'affichage. Avec climb, on remonte
// au premier parent encore présent si le dossier a disparu.
func (p *Panel) load(side int, path, focus string, climb bool) tea.Cmd {
	p.seq++
	seq := p.seq
	p.want = path
	return func() tea.Msg {
		m := loadedMsg{side: side, seq: seq, path: path, focus: focus}
		for {
			var ds []fs.DirEntry
			ds, m.err = os.ReadDir(m.path)
			if m.err != nil && climb && errors.Is(m.err, fs.ErrNotExist) && m.path != "/" {
				m.path = filepath.Dir(m.path)
				continue
			}
			if m.err != nil {
				return m
			}
			for _, d := range ds {
				fi, err := d.Info()
				if err != nil {
					continue
				}
				e := Entry{Name: d.Name(), Dir: fi.IsDir(), Size: fi.Size(), Mtime: fi.ModTime()}
				if fi.Mode()&fs.ModeSymlink != 0 {
					e.Link = true
					if t, err := os.Stat(filepath.Join(m.path, e.Name)); err == nil {
						e.Dir, e.Size = t.IsDir(), t.Size()
					}
				}
				m.ents = append(m.ents, e)
			}
			if fi, err := os.Stat(m.path); err == nil {
				m.mtime = fi.ModTime()
			}
			m.free, m.tot, _ = freeSpace(m.path)
			return m
		}
	}
}

func (p *Panel) apply(m loadedMsg) {
	focus := m.focus
	same := p.Path == m.path
	if same {
		if focus == "" {
			if e, ok := p.Current(); ok {
				focus = e.Name
			}
		}
	} else {
		p.Marks, p.Filter, p.Cursor, p.Top = map[string]bool{}, "", 0, 0
	}
	p.Path, p.All, p.mtime, p.Free, p.Total = m.path, m.ents, m.mtime, m.free, m.tot
	names := map[string]bool{}
	for _, e := range p.All {
		names[e.Name] = true
	}
	for n := range p.Marks {
		if !names[n] {
			delete(p.Marks, n)
		}
	}
	p.refresh(focus)
}

// refresh recalcule la vue filtrée et triée en gardant le curseur sur focus.
func (p *Panel) refresh(focus string) {
	p.View = p.View[:0:0]
	f := strings.ToLower(p.Filter)
	for _, e := range p.All {
		if !p.Hidden && strings.HasPrefix(e.Name, ".") {
			delete(p.Marks, e.Name)
			continue
		}
		if f != "" && !strings.Contains(strings.ToLower(e.Name), f) {
			continue
		}
		p.View = append(p.View, e)
	}
	sort.SliceStable(p.View, func(i, j int) bool {
		a, b := p.View[i], p.View[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		switch p.Sort {
		case BySize:
			if a.Size != b.Size && !a.Dir {
				return a.Size > b.Size
			}
		case ByDate:
			if !a.Mtime.Equal(b.Mtime) {
				return a.Mtime.After(b.Mtime)
			}
		case ByExt:
			x, y := strings.ToLower(filepath.Ext(a.Name)), strings.ToLower(filepath.Ext(b.Name))
			if x != y && !a.Dir {
				return x < y
			}
		}
		return natLess(a.Name, b.Name)
	})
	for i, e := range p.View {
		if e.Name == focus {
			p.Cursor = i
			break
		}
	}
	p.move(0)
}

func (p *Panel) move(d int) {
	p.Cursor = max(0, min(p.Cursor+d, len(p.View)-1))
}

func (p *Panel) Current() (Entry, bool) {
	if p.Cursor < len(p.View) {
		return p.View[p.Cursor], true
	}
	return Entry{}, false
}

// Targets : les éléments cochés, sinon celui sous le curseur. Les éléments
// cochés mais masqués par le filtre restent inclus.
func (p *Panel) Targets() []string {
	var out []string
	if len(p.Marks) > 0 {
		all := append([]Entry(nil), p.All...)
		sort.Slice(all, func(i, j int) bool { return natLess(all[i].Name, all[j].Name) })
		for _, e := range all {
			if p.Marks[e.Name] {
				out = append(out, filepath.Join(p.Path, e.Name))
			}
		}
		return out
	}
	if e, ok := p.Current(); ok {
		out = append(out, filepath.Join(p.Path, e.Name))
	}
	return out
}

// natLess : insensible à la casse, et « film 2 » avant « film 10 ».
func natLess(a, b string) bool {
	x, y := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	i, j := 0, 0
	digit := func(r rune) bool { return r >= '0' && r <= '9' }
	for i < len(x) && j < len(y) {
		if digit(x[i]) && digit(y[j]) {
			si, sj := i, j
			for i < len(x) && digit(x[i]) {
				i++
			}
			for j < len(y) && digit(y[j]) {
				j++
			}
			n, m := strings.TrimLeft(string(x[si:i]), "0"), strings.TrimLeft(string(y[sj:j]), "0")
			if len(n) != len(m) {
				return len(n) < len(m)
			}
			if n != m {
				return n < m
			}
			continue
		}
		if x[i] != y[j] {
			return x[i] < y[j]
		}
		i++
		j++
	}
	if len(x)-i != len(y)-j {
		return len(x)-i < len(y)-j
	}
	return a < b
}

// clean neutralise les caractères de contrôle d'un nom avant affichage.
func clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '�'
		}
		return r
	}, s)
}

func human(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d o", n)
	}
	v, u := float64(n), -1
	for v >= 999.5 && u < 4 {
		v /= 1000
		u++
	}
	unit := []string{"ko", "Mo", "Go", "To", "Po"}[u]
	if v < 10 {
		return strings.Replace(fmt.Sprintf("%.1f %s", v, unit), ".", ",", 1)
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}

func frErr(err error) string {
	for _, e := range []struct {
		no  syscall.Errno
		txt string
	}{
		{syscall.EACCES, "permission refusée"},
		{syscall.EPERM, "opération non permise"},
		{syscall.ENOENT, "introuvable"},
		{syscall.EEXIST, "existe déjà"},
		{syscall.ENOSPC, "disque plein"},
		{syscall.EDQUOT, "quota disque dépassé"},
		{syscall.EROFS, "disque en lecture seule"},
		{syscall.ENOTEMPTY, "dossier non vide"},
		{syscall.EBUSY, "élément occupé"},
		{syscall.ENAMETOOLONG, "nom trop long"},
		{syscall.ENOTDIR, "ce n'est pas un dossier"},
		{syscall.EIO, "erreur de lecture/écriture du disque"},
	} {
		if errors.Is(err, e.no) {
			// Garder le contexte quand le message a été enrichi en français.
			var pe *fs.PathError
			var le *os.LinkError
			full := err.Error()
			if errors.As(err, &pe) {
				return strings.Replace(full, pe.Error(), e.txt, 1)
			}
			if errors.As(err, &le) {
				return strings.Replace(full, le.Error(), e.txt, 1)
			}
			return strings.Replace(full, e.no.Error(), e.txt, 1)
		}
	}
	return err.Error()
}
