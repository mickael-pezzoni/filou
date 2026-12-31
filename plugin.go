package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Un plugin est un programme quelconque placé dans le dossier de plugins.
// filou l'appelle avec un dossier en argument ; il répond par un tableau JSON
// de Mark. filou ne sait rien de ce que fait le plugin. Voir PLUGINS.md.

const (
	pluginEvery   = 10 * time.Second
	pluginTimeout = 8 * time.Second
	badgeMax      = 10
)

// Mark est ce qu'un plugin dit d'un élément du dossier.
type Mark struct {
	Name  string `json:"name"`
	Badge string `json:"badge"` // texte court affiché dans la liste
	Color string `json:"color"` // green, yellow, red ou gray
	Info  string `json:"info"`  // détail affiché dans les infos de l'élément
}

type Plugin struct {
	name, path string
	busy       map[string]bool            // dossiers en cours d'interrogation
	marks      map[string]map[string]Mark // dossier, puis nom
	err        string
}

type pluginTickMsg struct{}
type marksMsg struct {
	pl    *Plugin
	dir   string
	marks map[string]Mark
	err   error
}

func pluginDir() string {
	c, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(c, "filou", "plugins")
}

func findPlugins(dir string) (out []*Plugin) {
	ds, _ := os.ReadDir(dir) // trié par nom
	for _, d := range ds {
		p := filepath.Join(dir, d.Name())
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		name := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		out = append(out, &Plugin{name: clean(name), path: p, busy: map[string]bool{}, marks: map[string]map[string]Mark{}})
	}
	return
}

// call lance le plugin et lit sa réponse JSON dans out.
func (pl *Plugin) call(out any, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), pluginTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, pl.path, args...)
	c.WaitDelay = time.Second
	var stderr bytes.Buffer
	c.Stderr = &stderr
	b, err := c.Output()
	if ctx.Err() != nil {
		return errors.New("pas de réponse")
	}
	if err != nil {
		if s, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); s != "" {
			return errors.New(s)
		}
		return err
	}
	if len(bytes.TrimSpace(b)) > 0 && json.Unmarshal(b, out) != nil {
		return errors.New("réponse illisible")
	}
	return nil
}

func (pl *Plugin) ask(dir string) (map[string]Mark, error) {
	var l []Mark
	if err := pl.call(&l, dir); err != nil {
		return nil, err
	}
	out := map[string]Mark{}
	for _, k := range l {
		k.Badge, k.Info = clean(k.Badge), clean(k.Info)
		out[k.Name] = k
	}
	return out, nil
}

// askPlugins interroge les plugins, en arrière-plan, sur les dossiers affichés.
func (m *Model) askPlugins(dirs ...string) tea.Cmd {
	var cmds []tea.Cmd
	for _, pl := range m.plugins {
		for _, d := range dirs {
			if pl.busy[d] {
				continue
			}
			pl.busy[d] = true
			cmds = append(cmds, func() tea.Msg {
				k, err := pl.ask(d)
				return marksMsg{pl, d, k, err}
			})
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) pluginTick() tea.Cmd {
	if len(m.plugins) == 0 {
		return nil
	}
	return tea.Tick(pluginEvery, func(time.Time) tea.Msg { return pluginTickMsg{} })
}

func (m *Model) gotMarks(r marksMsg) {
	delete(r.pl.busy, r.dir)
	for d := range r.pl.marks { // ne garder que les dossiers affichés
		if d != m.p[0].Path && d != m.p[1].Path {
			delete(r.pl.marks, d)
		}
	}
	if r.err != nil {
		delete(r.pl.marks, r.dir) // mieux vaut rien qu'un état périmé
		// Prévenir une fois, pas à chaque rafraîchissement.
		if s := clean(r.err.Error()); s != r.pl.err {
			r.pl.err = s
			m.warn("Plugin " + r.pl.name + " : " + s)
		}
		return
	}
	r.pl.err = ""
	r.pl.marks[r.dir] = r.marks
}

// badge renvoie le premier badge donné par les plugins pour un élément.
func (m *Model) badge(dir, name string) (Mark, bool) {
	for _, pl := range m.plugins {
		if k, ok := pl.marks[dir][name]; ok && k.Badge != "" {
			return k, true
		}
	}
	return Mark{}, false
}

// badgeWidth est la largeur de la colonne des badges, 0 s'il n'y en a pas.
func (m *Model) badgeWidth(p *Panel) int {
	w := 0
	if len(m.plugins) > 0 {
		for _, e := range p.View {
			if k, ok := m.badge(p.Path, e.Name); ok {
				w = max(w, min(badgeMax, ansi.StringWidth(k.Badge))+1)
			}
		}
	}
	return w
}

func (m *Model) pluginInfo(dir, name string) (out []string) {
	for _, pl := range m.plugins {
		if k, ok := pl.marks[dir][name]; ok && k.Info != "" {
			out = append(out, pl.name+" : "+k.Info)
		}
	}
	return
}

func (k Mark) style() lipgloss.Style {
	switch k.Color {
	case "green":
		return sGood
	case "yellow":
		return lipgloss.NewStyle().Foreground(cMark)
	case "red":
		return sBad
	}
	return sDim
}

// Action est une commande proposée par un plugin dans le menu « p ».
type Action struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	pl    *Plugin
}

// Result est ce que répond un plugin après une action.
type Result struct {
	Select  []string `json:"select"`  // noms à cocher dans le dossier
	Message string   `json:"message"` // texte affiché en bas de l'écran
}

type actionsMsg struct {
	dir  string
	acts []Action
}
type resultMsg struct {
	act Action
	dir string
	res Result
	err error
}

// pluginMenu demande aux plugins leurs actions, puis ouvre le menu.
func (m *Model) pluginMenu() tea.Cmd {
	if len(m.plugins) == 0 {
		m.say("Aucun plugin actif")
		return nil
	}
	pls, dir := m.plugins, m.cur().Path
	return func() tea.Msg {
		got := make([][]Action, len(pls))
		var wg sync.WaitGroup
		for i, pl := range pls {
			wg.Go(func() {
				// Un plugin sans action peut répondre n'importe quoi : l'ignorer.
				if pl.call(&got[i], "--actions") != nil {
					got[i] = nil
				}
			})
		}
		wg.Wait()
		r := actionsMsg{dir: dir}
		for i, l := range got {
			for _, a := range l {
				if a.ID != "" && a.Title != "" {
					a.pl = pls[i]
					r.acts = append(r.acts, a)
				}
			}
		}
		return r
	}
}

func (m *Model) gotActions(r actionsMsg) {
	if m.dlg.kind != dNone || r.dir != m.cur().Path {
		return // l'utilisateur est passé à autre chose
	}
	if len(r.acts) == 0 {
		m.say("Les plugins ne proposent aucune action")
		return
	}
	d := Dialog{kind: dActions, title: "Actions des plugins", acts: r.acts}
	for _, a := range r.acts {
		d.paths2 = append(d.paths2, a.pl.name+" : "+clean(a.Title))
	}
	m.open(d)
}

func (m *Model) runAction(a Action) tea.Cmd {
	dir := m.cur().Path
	m.say(clean(a.Title) + "…")
	return func() tea.Msg {
		r := resultMsg{act: a, dir: dir}
		r.err = a.pl.call(&r.res, "--action", a.ID, dir)
		return r
	}
}

func (m *Model) gotResult(r resultMsg) {
	if r.err != nil {
		m.warn("Plugin " + r.act.pl.name + " : " + clean(r.err.Error()))
		return
	}
	p := m.cur()
	if p.Path != r.dir {
		p = m.other()
	}
	if p.Path != r.dir {
		m.say("Action abandonnée : tu as changé de dossier")
		return
	}
	want := map[string]bool{}
	for _, n := range r.res.Select {
		want[n] = true
	}
	n := 0
	for _, e := range p.View { // ne jamais cocher un élément masqué
		if want[e.Name] && m.sel.add(filepath.Join(p.Path, e.Name), e) {
			n++
		}
	}
	s := clean(r.res.Message)
	if n > 0 {
		s = strings.TrimPrefix(s+", "+plural(n, "élément coché"), ", ")
	} else if s == "" {
		s = "Rien à cocher dans ce dossier"
	}
	m.say(s)
}
