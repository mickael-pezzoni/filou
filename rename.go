package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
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

// PlanRename calcule les nouveaux noms. L'extension des fichiers est
// conservée. {n} dans le remplacement devient un numéro ; si « find » est
// vide, le remplacement devient le nom complet.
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
	if find == "" && !strings.Contains(repl, "{n}") && len(paths) > 1 {
		return nil, errors.New("sans texte cherché, mets {n} dans le nouveau nom pour numéroter")
	}
	width := max(2, len(fmt.Sprint(len(paths))))
	seen := map[string]bool{}
	var out []Pair
	for i, p := range paths {
		stem, ext := filepath.Base(p), ""
		if !isDir(p) {
			stem, ext = splitExt(stem)
		}
		r := strings.ReplaceAll(repl, "{n}", fmt.Sprintf("%0*d", width, i+1))
		n := r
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
