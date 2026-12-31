package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	cAccent = lipgloss.Color("39")
	cMark   = lipgloss.Color("214")
	cDim    = lipgloss.Color("244")
	cBad    = lipgloss.Color("203")
	cGood   = lipgloss.Color("78")

	sDim    = lipgloss.NewStyle().Foreground(cDim)
	sDir    = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sMark   = lipgloss.NewStyle().Foreground(cMark).Bold(true)
	sCursor = lipgloss.NewStyle().Background(cAccent).Foreground(lipgloss.Color("16")).Bold(true)
	sCurMk  = sCursor.Background(cMark)
	sIdle   = lipgloss.NewStyle().Underline(true)
	sBad    = lipgloss.NewStyle().Foreground(cBad).Bold(true)
	sGood   = lipgloss.NewStyle().Foreground(cGood)
	sKey    = lipgloss.NewStyle().Foreground(lipgloss.Color("16")).Background(lipgloss.Color("250"))
	sTitle  = lipgloss.NewStyle().Bold(true)
)

var helpLines = []string{
	"SE DÉPLACER",
	"  ↑ ↓            monter, descendre",
	"  → ou Entrée    ouvrir le dossier (Entrée sur un fichier : infos)",
	"  ← ou Retour    dossier parent",
	"  Tab            changer de panneau",
	"  g              aller à un chemin (Tab complète)",
	"  b / B          ouvrir les favoris / ajouter ce dossier",
	"  =              même dossier dans l'autre panneau",
	"  ~ / T          dossier personnel / corbeille de ce disque",
	"",
	"CHOISIR",
	"  Espace         cocher ou décocher",
	"  a / *          tout cocher / inverser",
	"  +              cocher par motif, ex. *.mkv",
	"  /              filtrer la liste",
	"  v              voir la sélection, retirer un élément",
	"  Échap          retirer le filtre, puis vider la sélection",
	"  La sélection est gardée quand tu changes de dossier.",
	"",
	"AGIR (sur la sélection, sinon l'élément du curseur)",
	"  c ou F5        copier vers l'autre panneau",
	"  m ou F6        déplacer vers l'autre panneau",
	"  r ou F2        renommer ; si plusieurs, masque comme « Episodes {n} »",
	"  d ou Suppr     mettre à la corbeille",
	"  D              supprimer définitivement",
	"  n ou F7        nouveau dossier",
	"  o              ouvrir avec l'application par défaut",
	"  u              annuler (corbeille, déplacement, renommage)",
	"",
	"DIVERS",
	"  s / .          changer le tri / fichiers cachés",
	"  t              afficher ou non la taille des dossiers",
	"  x / e          interrompre les opérations / voir les erreurs",
	"  Ctrl+R         actualiser",
	"  q              quitter",
}

// fit coupe ou complète s pour occuper exactement w colonnes.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// fitLeft garde la fin de la chaîne, utile pour les chemins.
func fitLeft(s string, w int) string {
	if n := ansi.StringWidth(s); n > w && w > 1 {
		return ansi.TruncateLeft(s, n-w+1, "…")
	}
	return s
}

func (m *Model) listHeight() int { return max(1, m.h-7) }
func (m *Model) textRows() int   { return max(1, m.h-8) }

func (m *Model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.WindowTitle = "filou"
	if m.w < 40 || m.h < 12 {
		v.Content = "Terminal trop petit (40×12 minimum)"
		return v
	}
	var panes string
	if m.w < 80 { // trop étroit pour deux panneaux
		panes = m.panel(m.act, m.w)
	} else {
		l := m.w / 2
		panes = lipgloss.JoinHorizontal(lipgloss.Top, m.panel(0, l), m.panel(1, m.w-l))
	}
	screen := panes + "\n" + m.selLine() + "\n" + m.statusLine() + "\n" + m.hints()
	if m.dlg.kind == dFilter {
		m.dlg.in[0].SetWidth(m.w - 14)
		screen = panes + "\n" + m.selLine() + "\n" + fit("Filtrer "+m.dlg.in[0].View(), m.w) + "\n" + fit(sDim.Render("Entrée garder   Échap retirer"), m.w)
	} else if m.dlg.kind != dNone {
		box := m.dialog()
		x, y := (m.w-lipgloss.Width(box))/2, max(0, (m.h-lipgloss.Height(box))/2)
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen), lipgloss.NewLayer(box).X(x).Y(y).Z(1)).Render()
	}
	v.Content = screen
	return v
}

// selLine rappelle en permanence ce qui est sélectionné, tous dossiers confondus.
func (m *Model) selLine() string {
	if len(m.sel) == 0 {
		return fit(sDim.Render(" Aucune sélection"), m.w)
	}
	t := " ✓ " + m.sel.summary(m.sizes)
	if k := "   v voir   Échap vider"; ansi.StringWidth(t+k) <= m.w {
		return fit(sMark.Render(t)+sDim.Render(k), m.w)
	}
	return fit(sMark.Render(t), m.w)
}

func (m *Model) panel(side, w int) string {
	p, active := m.p[side], side == m.act
	in, rows := w-2, m.listHeight()
	if p.Cursor < p.Top {
		p.Top = p.Cursor
	}
	if p.Cursor >= p.Top+rows {
		p.Top = p.Cursor - rows + 1
	}
	p.Top = max(0, min(p.Top, len(p.View)-rows))

	border, title := sDim, sDim
	if active {
		border, title = lipgloss.NewStyle().Foreground(cAccent), sDir
	}
	head := " " + fitLeft(clean(p.Path), in-4) + " "
	var b strings.Builder
	b.WriteString(border.Render("╭─") + title.Render(head) + border.Render(strings.Repeat("─", max(0, in-1-ansi.StringWidth(head)))+"╮") + "\n")
	bar := border.Render("│")

	dateW := 0
	if in >= 52 {
		dateW = 12
	}
	nameW := in - 3 - 9 - dateW
	badgeW := m.badgeWidth(p)
	if nameW-badgeW < 12 {
		badgeW = 0
	}
	nameW -= badgeW
	arrow := func(s SortMode, t string) string {
		if p.Sort == s {
			return t + "↓"
		}
		return t
	}
	h := "  " + fit(arrow(ByName, "Nom"), nameW+badgeW) + padLeft(arrow(BySize, "Taille"), 9)
	if p.Sort == ByExt {
		h = "  " + fit("Nom (par type)", nameW+badgeW) + padLeft("Taille", 9)
	}
	if dateW > 0 {
		h += padLeft(arrow(ByDate, "Modifié"), dateW)
	}
	b.WriteString(bar + sDim.Render(fit(h, in)) + bar + "\n")
	_, inside := m.sel.cover(p.Path)
	for i := 0; i < rows; i++ {
		n := p.Top + i
		line := strings.Repeat(" ", in)
		if len(p.View) == 0 && i == 0 {
			t := "  (vide)"
			if p.Filter != "" {
				t = "  (aucun résultat)"
			}
			line = sDim.Render(fit(t, in))
		}
		if n < len(p.View) {
			e := p.View[n]
			_, mk := m.sel[filepath.Join(p.Path, e.Name)]
			mk = mk || inside
			pre, name, size := "  ", clean(e.Name), m.sizes.text(filepath.Join(p.Path, e.Name), e)
			if mk {
				pre = "✓ "
			}
			if e.Dir {
				name += "/"
			}
			if e.Link {
				name += " →"
			}
			left := pre + fit(name, nameW)
			mark, _ := m.badge(p.Path, e.Name)
			badge := ""
			if badgeW > 0 {
				badge = padLeft(ansi.Truncate(mark.Badge, badgeW-1, "…"), badgeW)
			}
			right := padLeft(size, 9)
			if dateW > 0 {
				right += padLeft(shortDate(e.Mtime), dateW)
			}
			right += " "
			switch {
			case active && n == p.Cursor && mk:
				line = sCurMk.Render(left + badge + right)
			case active && n == p.Cursor:
				line = sCursor.Render(left + badge + right)
			default:
				st := lipgloss.NewStyle()
				if e.Dir {
					st = sDir
				}
				if mk {
					st = sMark
				}
				if n == p.Cursor {
					st = st.Inherit(sIdle)
				}
				line = st.Render(left) + mark.style().Render(badge) + sDim.Render(right)
			}
		}
		b.WriteString(bar + line + bar + "\n")
	}
	foot := " " + plural(len(p.View), "élément")
	items := map[string]Entry{}
	for _, e := range p.View {
		items[filepath.Join(p.Path, e.Name)] = e
	}
	if n, exact := m.sizes.sum(items); exact && len(items) > 0 {
		foot += ", " + human(n)
	}
	here := 0
	for q := range m.sel {
		if filepath.Dir(q) == p.Path {
			here++
		}
	}
	if here > 0 {
		foot += fmt.Sprintf(" · %d ✓ ici", here)
	}
	if p.Filter != "" {
		foot += " · filtre : " + clean(p.Filter)
	}
	foot += " "
	free := ""
	if p.Total > 0 {
		free = " " + human(int64(p.Free)) + " libres "
	}
	foot = ansi.Truncate(foot, max(0, in-3-ansi.StringWidth(free)), "… ")
	fs := sDim
	if here > 0 {
		fs = sMark
	}
	gap := max(0, in-2-ansi.StringWidth(foot)-ansi.StringWidth(free))
	b.WriteString(border.Render("╰─") + fs.Render(foot) + border.Render(strings.Repeat("─", gap)) + sDim.Render(free) + border.Render("─╯"))
	return b.String()
}

func padLeft(s string, w int) string { return strings.Repeat(" ", max(0, w-ansi.StringWidth(s))) + s }

func shortDate(t time.Time) string {
	if time.Since(t) < 300*24*time.Hour && time.Until(t) < 24*time.Hour {
		return t.Format("02/01 15:04")
	}
	return t.Format("02/01/2006")
}

// statusLine occupe deux lignes : progression, puis dernier message.
func (m *Model) statusLine() string {
	var run *Job
	var st Status
	for _, j := range m.jobs {
		s := j.Status()
		if run == nil || (s.Running && !st.Running) {
			run, st = j, s
		}
	}
	prog := ""
	if run != nil {
		prog = verbs[run.Kind][0]
		if !st.Running {
			prog += " : en attente"
		} else if st.Total > 0 {
			f := min(1, float64(st.Bytes)/float64(st.Total))
			n := max(8, min(30, m.w/4))
			full := int(f * float64(n))
			prog += " " + sGood.Render(strings.Repeat("█", full)) + sDim.Render(strings.Repeat("░", n-full)) + fmt.Sprintf(" %d %%", int(f*100))
			if el := time.Since(st.Start).Seconds(); el > 1 && st.Bytes > 0 {
				sp := float64(st.Bytes) / el
				prog += fmt.Sprintf("  %s/s", human(int64(sp)))
				left := time.Duration(max(0, float64(st.Total-st.Bytes))/sp) * time.Second
				prog += "  reste " + left.Round(time.Second).String()
			}
		}
		if len(m.jobs) > 1 {
			prog += fmt.Sprintf("  (+%d en file)", len(m.jobs)-1)
		}
		prog += "  " + clean(st.File)
	}
	s := m.status
	if m.bad {
		s = sBad.Render(s)
	} else {
		s = sGood.Render(s)
	}
	return fit(prog, m.w) + "\n" + fit(s, m.w)
}

func (m *Model) hints() string {
	h := []string{"Espace", "cocher", "c", "copier", "m", "déplacer", "d", "corbeille", "r", "renommer", "/", "filtrer", "u", "annuler", "?", "aide", "q", "quitter"}
	s := ""
	for i := 0; i < len(h); i += 2 {
		n := sKey.Render(" "+h[i]+" ") + " " + h[i+1] + "  "
		if ansi.StringWidth(s)+ansi.StringWidth(n) > m.w {
			break
		}
		s += n
	}
	return fit(s, m.w)
}

func (m *Model) dialog() string {
	d := &m.dlg
	w := min(78, m.w-4)
	in := w - 4
	var l []string
	add := func(s string) { l = append(l, fit(s, in)) }
	keys := ""
	switch d.kind {
	case dConfirm:
		for _, s := range d.lines {
			add(s)
		}
		keys = "Entrée oui   Échap non"
	case dInput:
		for _, s := range d.lines {
			add(s)
		}
		d.in[0].SetWidth(in - 4)
		add(d.in[0].View())
		keys = "Entrée valider   Échap annuler"
		if strings.Contains(d.in[0].Value(), "/") {
			keys += "   Tab compléter"
		}
	case dRename:
		labels := []string{"Chercher       ", "Remplacer par  "}
		tip := "{n} = numéro. L'extension est conservée."
		switch d.mode {
		case byMask:
			labels = []string{"", "Nouveau nom    "}
			tip = "Ex. Episodes {n} · {n} 1, 2, 3 · {nn} 01 · {n:5} dès 5 · {nom} actuel"
		case byRegex:
			tip = "Expression régulière, $1 = groupe, {n} = numéro. Extension conservée."
		}
		for i, t := range labels {
			if t != "" {
				d.in[i].SetWidth(in - 20)
				add(t + d.in[i].View())
			}
		}
		add(sDim.Render(tip))
		add("")
		lim := max(1, min(8, m.h-14))
		half := (in - 3) / 2
		for i, p := range d.plan {
			if i == lim {
				break
			}
			add(sDim.Render(fit(clean(filepath.Base(p.From)), half)) + " → " + sGood.Render(fit(clean(filepath.Base(p.To)), half)))
		}
		add(sDim.Render(fmt.Sprintf("%d sur %d à renommer", len(d.plan), len(d.paths))))
		keys = "Entrée renommer   Ctrl+R " + []string{"chercher/remplacer", "expression régulière", "masque"}[d.mode] + "   Échap annuler"
		if d.mode != byMask {
			keys = "Tab champ   " + keys
		}
	case dConflict:
		for _, s := range d.lines {
			add(s)
		}
		add("")
		for i, s := range []string{"i  Ignorer les doublons", "r  Remplacer (les dossiers sont fusionnés)", "g  Garder les deux, avec un numéro"} {
			if i == d.sel {
				l = append(l, sCursor.Render(fit(" "+s, in)))
			} else {
				add(" " + s)
			}
		}
		keys = "Entrée choisir   Échap annuler"
	case dFavs, dSel:
		if len(d.paths2) == 0 {
			add("Aucun favori. Appuie sur B dans un dossier pour l'ajouter.")
		}
		rows := m.textRows()
		top := max(0, d.sel-rows+1)
		for i := top; i < min(len(d.paths2), top+rows); i++ {
			n := " "
			if i < 9 && d.kind == dFavs {
				n = fmt.Sprint(i + 1)
			}
			s := " " + n + "  " + fitLeft(clean(d.paths2[i]), in-5)
			if i == d.sel {
				l = append(l, sCursor.Render(fit(s, in)))
			} else {
				add(s)
			}
		}
		keys = "Entrée ouvrir   d retirer   Échap fermer"
		if d.kind == dSel {
			keys = "Entrée aller au dossier   Espace retirer   Échap fermer"
		}
	case dText:
		end := min(len(d.lines), d.scroll+m.textRows())
		for _, s := range d.lines[d.scroll:end] {
			if s != "" && !strings.HasPrefix(s, " ") && len(d.lines) == len(helpLines) && (s == strings.ToUpper(s) || strings.HasPrefix(s, "AGIR")) {
				s = sTitle.Render(s)
			}
			add(s)
		}
		keys = "Échap fermer"
		if len(d.lines) > m.textRows() {
			keys += "   ↑↓ défiler"
		}
	}
	if d.err != "" {
		for _, s := range strings.Split(ansi.Wrap(clean(d.err), in, ""), "\n") {
			add(sBad.Render(s))
		}
	}
	add("")
	add(sDim.Render(keys))
	c := cAccent
	st := sDir
	if d.danger {
		c, st = cBad, sBad
	}
	body := st.Render(fit(d.title, in)) + "\n\n" + strings.Join(l, "\n")
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c).Padding(0, 1).Render(body)
}
