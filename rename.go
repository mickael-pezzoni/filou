package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func validName(n string) error {
	switch {
	case strings.TrimSpace(n) == "":
		return errors.New("nom vide")
	case n == "." || n == "..":
		return errors.New("nom interdit")
	case strings.ContainsAny(n, "/\x00"):
		return errors.New("le nom ne peut pas contenir « / »")
	case len(n) > 255:
		return errors.New("nom trop long")
	}
	return nil
}

var counter = regexp.MustCompile(`\{(n+)(?::(\d{1,9}))?\}`)

// number remplace {n} par i+1, {nnn} par 001, et {n:5} commence à 5.
func number(s string, i int) string {
	return counter.ReplaceAllStringFunc(s, func(m string) string {
		g := counter.FindStringSubmatch(m)
		start := 1
		if g[2] != "" {
			start, _ = strconv.Atoi(g[2])
		}
		return fmt.Sprintf("%0*d", len(g[1]), start+i)
	})
}

// PlanRename calcule les nouveaux noms. L'extension des fichiers est
// conservée. Si « find » est vide, « repl » est un masque : le nouveau nom
// complet, où {nom} est le nom actuel. Les fichiers d'un même dossier qui ne
// diffèrent que par l'extension (vidéo et sous-titres) ont le même numéro.
func PlanRename(paths []string, isDir func(string) bool, find, repl string, useRe bool) ([]Pair, error) {
	var re *regexp.Regexp
	if useRe && find != "" {
		var err error
		if re, err = regexp.Compile(find); err != nil {
			return nil, errors.New("expression régulière invalide")
		}
	}
	if find == "" && repl == "" {
		return nil, nil
	}
	if find == "" && !counter.MatchString(repl) && !strings.Contains(repl, "{nom}") && len(paths) > 1 {
		return nil, errors.New("ajoute {n} au masque pour numéroter les fichiers")
	}
	nums := map[string]int{}
	seen := map[string]bool{}
	var out []Pair
	for _, p := range paths {
		stem, ext := filepath.Base(p), ""
		if !isDir(p) {
			stem, ext = splitExt(stem)
		}
		key := filepath.Join(filepath.Dir(p), stem)
		if isDir(p) {
			key += "/"
		}
		i, ok := nums[key]
		if !ok {
			i = len(nums)
			nums[key] = i
		}
		r := number(repl, i)
		n := strings.ReplaceAll(r, "{nom}", stem)
		if re != nil {
			n = re.ReplaceAllString(stem, r)
		} else if find != "" {
			n = strings.ReplaceAll(stem, find, r)
		}
		n = strings.TrimSpace(n)
		if err := validName(n); err != nil {
			return nil, fmt.Errorf("%s : %w", clean(filepath.Base(p)), err)
		}
		if err := validName(n + ext); err != nil {
			return nil, fmt.Errorf("%s : %w", clean(filepath.Base(p)), err)
		}
		to := filepath.Join(filepath.Dir(p), n+ext)
		if seen[to] {
			return nil, fmt.Errorf("deux éléments s'appelleraient « %s »", clean(n+ext))
		}
		seen[to] = true
		if to != p {
			out = append(out, Pair{p, to})
		}
	}
	return out, nil
}
