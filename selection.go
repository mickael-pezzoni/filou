package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Selection contient les éléments cochés, par chemin complet. Elle est commune
// aux deux panneaux et survit aux changements de dossier.
type Selection map[string]Entry

// cover renvoie l'élément coché qui contient p : p lui-même ou un dossier parent.
func (s Selection) cover(p string) (string, bool) {
	if len(s) == 0 {
		return "", false
	}
	for q := p; ; {
		// Un lien coché n'inclut pas le contenu du dossier qu'il désigne.
		if e, ok := s[p]; ok && (p == q || !e.Link) {
			return p, true
		}
		up := filepath.Dir(p)
		if up == p {
			return "", false
		}
		p = up
	}
}

// add coche p, sauf s'il est déjà inclus. Cocher un dossier remplace les
// éléments cochés à l'intérieur, pour ne jamais traiter deux fois un fichier.
func (s Selection) add(p string, e Entry) bool {
	if _, ok := s.cover(p); ok {
		return false
	}
	if e.Dir && !e.Link {
		for q := range s {
			if strings.HasPrefix(q, withSlash(p)) {
				delete(s, q)
			}
		}
	}
	s[p] = e
	return true
}

// paths renvoie les chemins triés, en oubliant les éléments disparus.
func (s Selection) paths() []string {
	out := make([]string, 0, len(s))
	for p := range s {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			delete(s, p)
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := filepath.Dir(out[i]), filepath.Dir(out[j])
		if a != b {
			return natLess(a, b)
		}
		return natLess(filepath.Base(out[i]), filepath.Base(out[j]))
	})
	return out
}

func parents(paths []string) int {
	d := map[string]bool{}
	for _, p := range paths {
		d[filepath.Dir(p)] = true
	}
	return len(d)
}

// summary : « 3 fichiers et 1 dossier sélectionnés, 12 Go ».
func (s Selection) summary(z *Sizes) string {
	files, dirs := 0, 0
	size, exact := z.sum(s)
	where := map[string]bool{}
	for p, e := range s {
		where[filepath.Dir(p)] = true
		if e.Dir {
			dirs++
		} else {
			files++
		}
	}
	t := ""
	switch {
	case files > 0 && dirs > 0:
		t = plural(files, "fichier") + " et " + plural(dirs, "dossier") + " sélectionnés"
	case files > 0:
		t = plural(files, "fichier sélectionné")
	default:
		t = plural(dirs, "dossier sélectionné")
	}
	if exact {
		t += ", " + human(size)
	} else if size > 0 {
		t += ", au moins " + human(size)
	}
	if len(where) > 1 {
		t += fmt.Sprintf(", dans %d emplacements", len(where))
	}
	return t
}
