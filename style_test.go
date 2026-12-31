package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestShortDate(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 56, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"2026-12-31 00:00": "auj. 00:00",
		"2026-12-30 21:14": "hier 21:14",
		"2026-12-29 23:59": "29 déc.",
		"2025-08-03 10:00": "août 2025",
		"2027-01-01 00:00": "01/01/2027",
	} {
		d, _ := time.Parse("2006-01-02 15:04", in)
		if got := shortDate(d, now); got != want {
			t.Errorf("%s : %q, attendu %q", in, got, want)
		}
	}
}

func TestKindOf(t *testing.T) {
	for _, c := range []struct {
		e Entry
		k fileKind
	}{
		{Entry{Name: "a.mkv", Dir: true}, kDir},
		{Entry{Name: "A.MKV", Exec: true}, kVideo},
		{Entry{Name: "outil", Exec: true}, kExec},
		{Entry{Name: "x.inconnu"}, kOther},
	} {
		if got := kindOf(c.e); got != c.k {
			t.Errorf("%+v : %d, attendu %d", c.e, got, c.k)
		}
	}
}

// Chaque ligne doit occuper exactement la largeur, et l'écran la hauteur.
func TestScreenSize(t *testing.T) {
	m := newModel("/tmp/un/chemin/assez/long/pour/etre/coupe/quelque/part", "/")
	es := []Entry{{Name: "Films", Dir: true}, {Name: strings.Repeat("très long ", 20) + ".mkv", Size: 4e9}, {Name: "日本語.txt"}, {Name: "lien", Link: true}}
	for _, p := range m.p {
		p.View, p.Free, p.Total = es, 10, 100
	}
	for _, setup := range []func(){
		func() {},
		func() { m.warn("Un message d'erreur " + strings.Repeat("long ", 40)) },
		func() { m.sel[m.p[0].Path+"/Films"] = es[0] },
	} {
		setup()
		for _, sz := range [][2]int{{40, 12}, {80, 24}, {111, 30}} {
			m.w, m.h = sz[0], sz[1]
			ls := strings.Split(m.View().Content, "\n")
			if len(ls) != m.h {
				t.Errorf("%v : %d lignes", sz, len(ls))
			}
			for i, l := range ls {
				if w := ansi.StringWidth(l); w != m.w {
					t.Error(fmt.Sprintf("%v ligne %d : %d colonnes : %s", sz, i, w, ansi.Strip(l)))
				}
			}
		}
	}
}
