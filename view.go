package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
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
	"  f              chercher les fichiers en double (ici, ou dossiers cochés)",
	"  x / e          interrompre les opérations / voir les erreurs",
	"  p              actions des plugins",
	"  Ctrl+R         actualiser",
	"  S              passer en administrateur (sudo), q pour en sortir",
	"  q              quitter (les copies continuent en arrière-plan)",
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

func (m *Model) listHeight() int { return max(1, m.h-6) }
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

// selLine rappelle en permanence ce qui est sélectionné, tous dossiers
// confondus. Pendant une opération, le dernier message s'affiche à sa droite.
func (m *Model) selLine() string {
	s := sDim.Render(" Aucune sélection")
	if len(m.sel) > 0 {
		n, more, _ := strings.Cut(m.sel.summary(m.sizes), ", ")
		s = chip(n, cMark) + sMark.UnsetBold().Render("  "+more)
	}
	if (len(m.jobs) > 0 || m.searching()) && m.status != "" {
		s += "   " + m.message()
	} else if len(m.sel) > 0 {
		if k := "    v voir   Échap vider"; ansi.StringWidth(s+k) <= m.w {
			s += sDim.Render(k)
		}
	}
	return fit(s, m.w)
}

func (m *Model) message() string {
	if m.bad {
		return sBad.Render(m.status)
	}
	return sGood.Render(m.status)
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

	border, title := sLine, sDim.Bold(true)
	if active {
		border, title = lipgloss.NewStyle().Foreground(cAccent), sDir
		if isRoot {
			border = lipgloss.NewStyle().Foreground(cBad)
		}
	}
	// Seul le dossier courant ressort dans le chemin.
	head := fitLeft(clean(tilde(p.Path)), in-4)
	cutAt := 0
	if i := strings.LastIndex(head, "/"); i < len(head)-1 {
		cutAt = i + 1
	}
	var b strings.Builder
	b.WriteString(border.Render("╭─ ") + sDim.Render(head[:cutAt]) + title.Render(head[cutAt:]) + border.Render(" "+strings.Repeat("─", max(0, in-3-ansi.StringWidth(head)))+"╮") + "\n")
	bar := border.Render("│")

	dateW := 0
	if in >= 52 {
		dateW = 12
	}
	nameW := in - 6 - 9 - dateW
	badgeW := m.badgeWidth(p)
	if nameW-badgeW < 12 {
		badgeW = 0
	}
	nameW -= badgeW
	arrow := func(s SortMode, t string) string {
		if p.Sort == s {
			return t + " ↓"
		}
		return t
	}
	h := "     " + fit(arrow(ByName, "Nom"), nameW+badgeW) + padLeft(arrow(BySize, "Taille"), 9)
	if p.Sort == ByExt {
		h = "     " + fit("Nom (par type)", nameW+badgeW) + padLeft("Taille", 9)
	}
	if dateW > 0 {
		h += padLeft(arrow(ByDate, "Modifié"), dateW)
	}
	b.WriteString(bar + sDim.Render(fit(h, in)) + bar + "\n")
	_, inside := m.sel.cover(p.Path)
	now := time.Now()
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
			name, size := clean(e.Name), m.sizes.text(filepath.Join(p.Path, e.Name), e)
			if e.Link {
				name += " →"
			}
			mark, _ := m.badge(p.Path, e.Name)
			badge := ""
			if badgeW > 0 {
				badge = padLeft(ansi.Truncate(mark.Badge, badgeW-1, "…"), badgeW)
			}
			date := ""
			if dateW > 0 {
				date = padLeft(shortDate(e.Mtime, now), dateW)
			}
			line = row(e, name, badge, mark.style(), padLeft(size, 9), date, nameW, mk, n == p.Cursor, active)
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
	foot = sDim.Render(foot)
	if here > 0 {
		foot += sMark.Render(fmt.Sprintf("  %d ✓", here))
	}
	if p.Filter != "" {
		foot += sDim.Render(" · filtre : " + clean(p.Filter))
	}
	foot += " "
	free, bar2 := "", ""
	if p.Total > 0 {
		free = " " + human(int64(p.Free)) + " libres "
		if n := min(10, in-4-ansi.StringWidth(foot+free)); n >= 5 {
			used := 1 - float64(p.Free)/float64(p.Total)
			c := cGood
			if used >= 0.95 {
				c = cBad
			} else if used >= 0.8 {
				c = cMark
			}
			bar2 = " " + gauge(used, n, c)
		}
	}
	right := bar2 + sDim.Render(free)
	foot = ansi.Truncate(foot, max(0, in-3-ansi.StringWidth(right)), "… ")
	gap := max(0, in-2-ansi.StringWidth(foot)-ansi.StringWidth(right))
	b.WriteString(border.Render("╰─") + foot + border.Render(strings.Repeat("─", gap)) + right + border.Render("─╯"))
	return b.String()
}

func padLeft(s string, w int) string { return strings.Repeat(" ", max(0, w-ansi.StringWidth(s))) + s }

// row dessine une ligne : repère du curseur, coche, symbole, nom,
// badge de plugin, taille, date.
func row(e Entry, name, badge string, badgeSt lipgloss.Style, size, date string, nameW int, mark, cursor, active bool) string {
	base := lipgloss.NewStyle()
	if !active {
		base = base.Faint(true)
	}
	switch {
	case cursor && active:
		base = base.Background(cCurBg)
	case mark:
		base = base.Background(cMarkBg)
	}
	k := kindOf(e)
	icon := base.Foreground(kindColor[k])
	text, dim, big := icon, base.Foreground(cDim), base.Foreground(cBig)
	if k == kDir {
		text = text.Bold(true)
	}
	if cursor && active {
		text, dim = base.Foreground(cText).Bold(true), base.Foreground(cText)
	}
	if cursor && active {
		badgeSt = text
	} else {
		badgeSt = badgeSt.Inherit(base)
	}
	cur, chk := " ", "  "
	if cursor {
		cur = "▌"
	}
	if mark {
		chk = "✓ "
	}
	if !strings.HasSuffix(size, " Go") && !strings.HasSuffix(size, " To") && !strings.HasSuffix(size, " Po") {
		big = dim
	}
	return base.Foreground(cAccent).Render(cur) + base.Foreground(cMark).Bold(true).Render(chk) +
		icon.Render(kindIcon[k]+" ") + text.Render(fit(name, nameW)) + badgeSt.Render(badge) + big.Render(size) + dim.Render(date+" ")
}

// tilde abrège le dossier personnel.
func tilde(p string) string {
	h, err := os.UserHomeDir()
	if err != nil || h == "/" || h == "" {
		return p
	}
	if p == h {
		return "~"
	}
	if r, ok := strings.CutPrefix(p, withSlash(h)); ok {
		return "~/" + r
	}
	return p
}

// statusLine montre l'opération en cours, sinon le dernier message.
func (m *Model) statusLine() string {
	var run *Job
	var st Status
	for _, j := range m.jobs {
		s := j.Status()
		if run == nil || (s.Running && !st.Running) {
			run, st = j, s
		}
	}
	if run == nil && m.searching() {
		return fit(chip("Doublons", cGood)+"  "+m.dupProgress(m.w)+sDim.Render("   f voir"), m.w)
	}
	if run == nil {
		return fit(" "+m.message(), m.w)
	}
	s := chip(verbs[run.Kind][0], cGood) + "  "
	file, info := clean(st.File), ""
	if !st.Running {
		info = "en attente"
	} else if st.Total > 0 {
		f := min(1, float64(st.Bytes)/float64(st.Total))
		info = gauge(f, max(8, min(40, m.w/3)), cGood) + sTitle.Render(fmt.Sprintf("  %d %%", int(f*100)))
		if el := time.Since(st.Start).Seconds(); el > 1 && st.Bytes > 0 {
			sp := float64(st.Bytes) / el
			left := time.Duration(max(0, float64(st.Total-st.Bytes))/sp) * time.Second
			info += sDim.Render(fmt.Sprintf("  %s/s  reste %s", human(int64(sp)), left.Round(time.Second)))
		}
	}
	if len(m.jobs) > 1 {
		info += sDim.Render(fmt.Sprintf("  (+%d en file)", len(m.jobs)-1))
	}
	// Le nom du fichier prend la place qui reste, sans chasser l'avancement.
	if room := m.w - ansi.StringWidth(s+info) - 2; file != "" && room >= 8 {
		s += ansi.Truncate(file, room, "…") + "  "
	}
	return fit(s+info, m.w)
}

func (m *Model) hints() string {
	h := []string{"Espace", "cocher", "c", "copier", "m", "déplacer", "d", "corbeille", "r", "renommer", "/", "filtrer", "u", "annuler", "?", "aide", "q", "quitter"}
	s := " "
	if isRoot {
		s = sBad.Reverse(true).Render(" ADMINISTRATEUR ") + "  "
		h = append([]string{"q", "quitter"}, h[:len(h)-2]...)
	}
	for i := 0; i < len(h); i += 2 {
		n := sKey.Render(h[i]) + " " + sDim.Render(h[i+1])
		if ansi.StringWidth(s)+ansi.StringWidth(n) > m.w {
			break
		}
		s += n + "   "
	}
	return fit(strings.TrimRight(s, " "), m.w)
}

func (m *Model) dialog() string {
	d := &m.dlg
	w := min(78, m.w-4)
	if d.kind == dDup { // chemins longs
		w = min(120, m.w-4)
	}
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
	case dFavs, dSel, dActions:
		if len(d.paths2) == 0 {
			add("Aucun favori. Appuie sur B dans un dossier pour l'ajouter.")
		}
		rows := m.textRows()
		top := max(0, d.sel-rows+1)
		for i := top; i < min(len(d.paths2), top+rows); i++ {
			n := " "
			if i < 9 && d.kind != dSel {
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
		if d.kind == dActions {
			keys = "Entrée lancer   Échap fermer"
		}
	case dDup:
		l, keys = m.dupLines(in)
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
