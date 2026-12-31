package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type dlgKind int

const (
	dNone     dlgKind = iota
	dConfirm          // question oui/non
	dInput            // une saisie
	dRename           // renommage en masse
	dConflict         // que faire des doublons
	dFavs
	dActions // actions des plugins
	dSel     // contenu de la sélection
	dText    // aide, infos, erreurs
	dFilter
	dDup // fichiers en double
)

// renMode est la façon de renommer en masse ; Ctrl+R passe à la suivante.
type renMode int

const (
	byMask renMode = iota
	byText
	byRegex
)

type Dialog struct {
	kind   dlgKind
	title  string
	lines  []string
	danger bool
	in     [2]textinput.Model
	focus  int
	mode   renMode
	sel    int
	scroll int
	err    string
	onOK   func(string) (tea.Cmd, error)
	id     int // pour rattacher un calcul de taille
	paths  []string
	dirs   map[string]bool
	job    *Job
	run    func() tea.Cmd
	plan   []Pair
	paths2 []string // favoris, sélection ou actions
	acts   []Action
}

type tickMsg struct{}
type pollMsg struct{}
type changedMsg [2]bool
type jobDoneMsg struct{ j *Job }
type sizeMsg struct {
	id    int
	size  int64
	files int
}
type execMsg struct{ err error }

type Model struct {
	w, h     int
	p        [2]*Panel
	act      int
	sel      Selection
	sizes    *Sizes
	dlg      Dialog
	dlgID    int
	stopSize context.CancelFunc
	q        *Jobs
	jobs     []*Job // en attente ou en cours
	undo     []*Undo
	errs     []string
	unseen   []string // résultats d'arrière-plan pas encore vus
	news     []string // résumé de ce qui s'est fini filou fermé
	status   string
	bad      bool
	ticking  bool
	plugins  []*Plugin
	every    time.Duration // entre deux mises à jour des plugins
	denied   []string      // refusés faute de droits, à reprendre avec S
	userFavs string        // en administrateur : favoris de l'utilisateur
	dup      *DupSearch    // recherche de doublons en cours ou finie
}

func newModel(l, r string) *Model {
	m := &Model{q: NewJobs(), sel: Selection{}, sizes: newSizes(), every: pluginEvery, w: 80, h: 24}
	for i, d := range []string{l, r} {
		m.p[i] = &Panel{Path: d, sizes: m.sizes}
	}
	return m
}

func (m *Model) cur() *Panel   { return m.p[m.act] }
func (m *Model) other() *Panel { return m.p[1-m.act] }

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.p[0].load(0, m.p[0].Path, "", true), m.p[1].load(1, m.p[1].Path, "", true), m.waitJob(), poll(), m.pluginTick(), tea.RequestBackgroundColor, m.firstTick())
}

func (m *Model) waitJob() tea.Cmd { return func() tea.Msg { return jobDoneMsg{<-m.q.done} } }
func poll() tea.Cmd               { return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return pollMsg{} }) }
func tick() tea.Cmd {
	return tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) say(s string)  { m.status, m.bad = s, false }
func (m *Model) warn(s string) { m.status, m.bad = s, true }

func (m *Model) reload(focus string) tea.Cmd {
	return tea.Batch(m.cur().load(m.act, m.cur().Path, focus, true), m.other().load(1-m.act, m.other().Path, "", true))
}

func (m *Model) firstTick() tea.Cmd {
	if m.ticking {
		return tick()
	}
	return nil
}

func (m *Model) cancelAll() (err error) {
	for _, j := range m.jobs {
		if e := j.stop(); e != nil {
			err = e
		}
	}
	return
}

// local renvoie les opérations qui s'arrêteraient avec filou.
func (m *Model) local() (out []*Job) {
	for _, j := range m.jobs {
		if j.bg == "" {
			out = append(out, j)
		}
	}
	return
}

func (m *Model) cancelLocal() {
	for _, j := range m.local() {
		j.stop()
	}
}

func (m *Model) start(j *Job) tea.Cmd {
	err := m.q.Add(j)
	m.jobs = append(m.jobs, j)
	m.status = ""
	if err != nil {
		m.warn("Arrière-plan impossible (" + frErr(err) + ") : garde filou ouvert")
	}
	m.denied = nil
	if j.Kind != KUndo {
		m.sel = Selection{}
	}
	return m.startTick()
}

// startTick anime l'avancement tant qu'il y a quelque chose en cours.
func (m *Model) startTick() tea.Cmd {
	if m.ticking {
		return nil
	}
	m.ticking = true
	return tick()
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		setTheme(msg.IsDark())
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case loadedMsg:
		p := m.p[msg.side]
		if msg.seq != p.seq {
			return m, nil
		}
		if msg.err != nil {
			m.warn(clean(msg.path) + " : " + frErr(msg.err))
			if denied(msg.err) && msg.path != p.Path && m.dlg.kind == dNone && msg.side == m.act {
				m.askAdmin("Accès refusé : "+clean(filepath.Base(msg.path)), msg.path)
			}
			return m, nil
		}
		moved := msg.path != p.Path
		first := p.mtime.IsZero()
		if moved {
			m.sizes.stop(msg.side)
			m.sizes.expire(sizeTTL)
		}
		p.apply(msg)
		m.prune(msg)
		cmd := m.sizes.next(msg.side, p)
		if moved || first {
			cmd = tea.Batch(cmd, m.askPlugins(p.Path))
		}
		return m, cmd
	case marksMsg:
		m.gotMarks(msg)
	case actionsMsg:
		m.gotActions(msg)
	case resultMsg:
		m.gotResult(msg)
	case pluginTickMsg:
		return m, tea.Batch(m.pluginTick(), m.refreshPlugins(time.Now()))
	case dirSizeMsg:
		if m.sizes.done(msg) {
			for _, p := range m.p {
				if p.Sort == BySize {
					p.resort()
				}
			}
			return m, m.sizes.next(msg.side, m.p[msg.side])
		}
	case tickMsg:
		if len(m.jobs) == 0 && !m.searching() {
			m.ticking = false
			return m, nil
		}
		return m, tick()
	case pollMsg:
		ps, ts := [2]string{m.p[0].Path, m.p[1].Path}, [2]time.Time{m.p[0].mtime, m.p[1].mtime}
		return m, func() tea.Msg {
			var c changedMsg
			for i := range ps {
				fi, err := os.Stat(ps[i])
				c[i] = !ts[i].IsZero() && (err != nil || !fi.ModTime().Equal(ts[i]))
			}
			return c
		}
	case changedMsg:
		cmds := []tea.Cmd{poll(), m.sizes.next(0, m.p[0]), m.sizes.next(1, m.p[1])}
		for i, c := range msg {
			// Ne pas interrompre une navigation déjà en cours.
			if c && m.p[i].want == m.p[i].Path {
				cmds = append(cmds, m.p[i].load(i, m.p[i].Path, "", true))
			}
		}
		return m, tea.Batch(cmds...)
	case jobDoneMsg:
		m.finish(msg.j)
		var cmd tea.Cmd
		if m.dup != nil && !m.dup.Running {
			cmd = m.dup.check()
		}
		return m, tea.Batch(m.waitJob(), m.reload(""), cmd)
	case sizeMsg:
		if msg.id == m.dlg.id && m.dlg.kind != dNone && len(m.dlg.lines) > 0 {
			m.dlg.lines[len(m.dlg.lines)-1] = fmt.Sprintf("Taille : %s, %s", human(msg.size), plural(msg.files, "fichier"))
		}
	case dupDoneMsg:
		m.dupDone(msg)
	case dupStaleMsg:
		msg.s.drop(msg.out)
	case adminMsg:
		return m, m.adminDone(msg)
	case execMsg:
		if msg.err != nil {
			m.warn("Ouverture impossible : " + msg.err.Error())
		}
	case tea.KeyPressMsg:
		m.markSeen()
		if m.dlg.kind != dNone {
			return m, m.dialogKey(msg)
		}
		return m, m.key(msg.String())
	default:
		if m.typing() {
			return m, m.feed(msg)
		}
	}
	return m, nil
}

func (m *Model) finish(j *Job) {
	for i, x := range m.jobs {
		if x == j {
			m.jobs = append(m.jobs[:i:i], m.jobs[i+1:]...)
			break
		}
	}
	m.touched(j)
	if j.bg != "" {
		m.unseen = append(m.unseen, j.bg)
	}
	st, v := j.Status(), verbs[j.Kind]
	if len(j.restore) > 0 {
		m.undo = append(m.undo, &Undo{Label: v[0], Pairs: j.restore, Trash: j.Kind == KTrash})
	}
	s := fmt.Sprintf("%s : %s", v[0], plural(st.Items, "élément"))
	if st.Skipped > 0 {
		s += fmt.Sprintf(", %s", plural(st.Skipped, "doublon ignoré"))
	}
	if st.Cancelled {
		s += ", interrompu"
	}
	if j.away {
		m.finishedAway(j, st, s)
		return
	}
	if len(st.Errors) > 0 {
		m.errs = st.Errors
		m.warn(s + fmt.Sprintf(", %s (e pour voir)", plural(len(st.Errors), "erreur")))
		if len(j.denied) > 0 {
			m.denied = j.denied
			m.status += ", S pour réessayer en administrateur"
		}
		return
	}
	if len(j.restore) > 0 {
		s += " (u pour annuler)"
	}
	m.say(s)
}

// finishedAway résume ce qui s'est fini pendant que filou était fermé, sans
// qu'une opération réussie cache les erreurs d'une autre.
func (m *Model) finishedAway(j *Job, st Status, s string) {
	if n := len(st.Errors); n > 0 {
		m.errs = append(m.errs, st.Errors...)
		m.denied = append(m.denied, j.denied...)
		s += ", " + plural(n, "erreur")
	}
	m.news = append(m.news, s)
	s = "Fini en ton absence · " + strings.Join(m.news, " · ")
	if len(m.errs) > 0 {
		m.warn(s + " (e pour voir)")
		return
	}
	m.say(s)
}

// touched remet en calcul les tailles des dossiers modifiés par j.
func (m *Model) touched(j *Job) {
	ps := append([]string(nil), j.Sources...)
	for _, s := range j.Sources {
		if j.Dest != "" {
			ps = append(ps, filepath.Join(j.Dest, filepath.Base(s)))
		}
	}
	pairs := j.restore
	if j.undo != nil {
		pairs = j.undo.Pairs
	}
	for _, p := range pairs {
		ps = append(ps, p.From, p.To)
	}
	m.sizes.touch(ps...)
	// Un calcul en cours a pu voir un état intermédiaire.
	m.sizes.stop(0)
	m.sizes.stop(1)
}

func plural(n int, s string) string {
	if n > 1 {
		w := strings.Fields(s)
		s = strings.Join(w, "s ") + "s"
	}
	return fmt.Sprintf("%d %s", n, s)
}

func (m *Model) page() int { return max(1, m.listHeight()-1) }

func (m *Model) key(k string) tea.Cmd {
	p := m.cur()
	switch k {
	case "up", "k":
		p.move(-1)
	case "down", "j":
		p.move(1)
	case "pgup", "ctrl+u":
		p.move(-m.page())
	case "pgdown", "ctrl+d":
		p.move(m.page())
	case "home":
		p.Cursor = 0
	case "end", "G":
		p.move(len(p.View))
	case "tab", "shift+tab":
		m.act = 1 - m.act
	case "enter", "right", "l":
		e, ok := p.Current()
		if ok && e.Dir {
			return p.load(m.act, filepath.Join(p.Path, e.Name), "", false)
		}
		if ok && k == "enter" {
			return m.info()
		}
	case "left", "h", "backspace":
		if p.Path != "/" {
			return p.load(m.act, filepath.Dir(p.Path), filepath.Base(p.Path), true)
		}
	case "~":
		if h, err := os.UserHomeDir(); err == nil {
			return p.load(m.act, h, "", false)
		}
	case "space", "insert":
		if e, ok := p.Current(); ok {
			m.toggle(p, e)
			p.move(1)
		}
	case "a", "ctrl+a":
		all := len(p.View) > 0
		for _, e := range p.View {
			_, in := m.sel.cover(filepath.Join(p.Path, e.Name))
			all = all && in
		}
		for _, e := range p.View {
			if path := filepath.Join(p.Path, e.Name); all {
				delete(m.sel, path)
			} else {
				m.sel.add(path, e)
			}
		}
		m.warnCovered(p)
	case "*":
		for _, e := range p.View {
			path := filepath.Join(p.Path, e.Name)
			if _, ok := m.sel[path]; ok {
				delete(m.sel, path)
			} else {
				m.sel.add(path, e)
			}
		}
		m.warnCovered(p)
	case "v":
		if len(m.sel) == 0 {
			m.say("Aucune sélection")
			return nil
		}
		m.open(Dialog{kind: dSel, title: "Sélection", paths2: m.sel.paths()})
	case "+":
		return m.input("Cocher par motif (ex. *.mkv)", "*", func(s string) (tea.Cmd, error) {
			n := 0
			for _, e := range p.View {
				ok, err := filepath.Match(strings.ToLower(s), strings.ToLower(e.Name))
				if err != nil {
					return nil, fmt.Errorf("motif invalide")
				}
				if ok && m.sel.add(filepath.Join(p.Path, e.Name), e) {
					n++
				}
			}
			m.say(plural(n, "élément coché"))
			return nil, nil
		})
	case "esc":
		if p.Filter != "" {
			m.setFilter("")
		} else if n := parents(m.sel.paths()); n > 1 {
			// Une sélection faite dans plusieurs dossiers est longue à refaire.
			m.confirm("Vider la sélection ?", []string{m.sel.summary(m.sizes) + "."}, false, func(string) (tea.Cmd, error) {
				m.sel = Selection{}
				return nil, nil
			})
		} else {
			m.sel = Selection{}
		}
		m.status = ""
	case "/":
		cmd := m.input("Filtrer", p.Filter, nil)
		m.dlg.kind = dFilter
		return cmd
	case "s":
		p.Sort = (p.Sort + 1) % 4
		m.refocus()
		m.say("Tri par " + sortNames[p.Sort])
	case ".":
		p.Hidden = !p.Hidden
		m.refocus()
	case "t":
		m.sizes.off = !m.sizes.off
		m.p[0].resort()
		m.p[1].resort()
		if m.sizes.off {
			m.sizes.stop(0)
			m.sizes.stop(1)
			m.say("Taille des dossiers masquée")
			return nil
		}
		m.say("Taille des dossiers affichée")
		return tea.Batch(m.sizes.next(0, m.p[0]), m.sizes.next(1, m.p[1]))
	case "=":
		return m.other().load(1-m.act, p.Path, "", false)
	case "ctrl+r":
		m.sizes.expire(0)
		return m.reload("")
	case "g":
		return m.input("Aller à", withSlash(p.Path), func(s string) (tea.Cmd, error) {
			d, err := m.dir(s)
			if denied(err) {
				d = filepath.Clean(m.expand(s))
				m.askAdmin("Accès refusé : "+clean(filepath.Base(d)), d)
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			return p.load(m.act, d, "", false), nil
		})
	case "T":
		t, _, err := trashFor(p.Path)
		if err != nil || !exists(filepath.Join(t, "files")) {
			m.say("La corbeille de ce disque est vide")
			return nil
		}
		return p.load(m.act, filepath.Join(t, "files"), "", false)
	case "f":
		return m.dups()
	case "p":
		return m.pluginMenu()
	case "b":
		return m.favs()
	case "B":
		m.addFav(p.Path)
	case "c", "f5":
		return m.transfer(KCopy)
	case "m", "f6":
		return m.transfer(KMove)
	case "d", "delete", "f8":
		return m.remove(KTrash)
	case "D", "shift+delete":
		return m.remove(KDelete)
	case "r", "f2":
		return m.rename()
	case "n", "f7":
		return m.input("Nouveau dossier", "", func(s string) (tea.Cmd, error) {
			if err := validName(s); err != nil {
				return nil, err
			}
			dir := filepath.Join(p.Path, s)
			if err := os.Mkdir(dir, 0o777); err != nil {
				return nil, frError{err}
			}
			likeParent(dir)
			return m.reload(s), nil
		})
	case "u":
		if len(m.undo) == 0 {
			m.say("Rien à annuler")
			return nil
		}
		u := m.undo[len(m.undo)-1]
		l := append([]string{plural(len(u.Pairs), "élément") + " :"}, m.names(pairsFrom(u.Pairs))...)
		m.confirm("Annuler : "+u.Label+" ?", l, false, func(string) (tea.Cmd, error) {
			m.undo = m.undo[:len(m.undo)-1]
			return m.start(&Job{Kind: KUndo, undo: u}), nil
		})
	case "x":
		if len(m.jobs) == 0 {
			m.say("Aucune opération en cours")
			return nil
		}
		m.confirm("Interrompre les opérations en cours ?", []string{plural(len(m.jobs), "opération") + ". Ce qui est déjà terminé reste en place."}, true, func(string) (tea.Cmd, error) {
			if err := m.cancelAll(); err != nil {
				return nil, frError{err}
			}
			return nil, nil
		})
	case "e":
		if len(m.errs) == 0 {
			m.say("Aucune erreur")
			return nil
		}
		m.open(Dialog{kind: dText, title: "Erreurs de la dernière opération en échec", lines: m.errs, danger: true})
	case "S":
		m.askAdmin("Mode administrateur", p.Path)
	case "o":
		if isRoot {
			m.say("Désactivé en administrateur : l'application s'ouvrirait avec les droits root")
			return nil
		}
		if e, ok := p.Current(); ok {
			path := filepath.Join(p.Path, e.Name)
			return func() tea.Msg { return execMsg{exec.Command("xdg-open", path).Run()} }
		}
	case "?", "f1":
		m.open(Dialog{kind: dText, title: "Touches", lines: helpLines})
	case "q", "ctrl+c", "f10":
		if len(m.jobs) == 0 && !m.searching() {
			return tea.Quit
		}
		m.confirm("Quitter ?", m.quitLines(), len(m.local()) > 0, func(string) (tea.Cmd, error) {
			return tea.Quit, nil
		})
	}
	return nil
}

// quitLines dit ce que deviennent les opérations en cours.
func (m *Model) quitLines() (l []string) {
	n := len(m.local())
	if bg := len(m.jobs) - n; bg > 0 {
		l = append(l, plural(bg, "transfert")+" en cours : la suite se fait en arrière-plan.")
		if m.userFavs != "" { // ouvert avec S
			l = append(l, "Pour voir où ça en est, repasse en administrateur avec S.")
		} else {
			l = append(l, "Rouvre filou pour voir où ça en est.")
		}
	}
	if n > 0 {
		l = append(l, plural(n, "opération")+" en cours : interruption en quittant.")
	}
	if m.searching() {
		l = append(l, "La recherche de doublons sera abandonnée.")
	}
	return
}

func withSlash(p string) string { return strings.TrimSuffix(p, "/") + "/" }

func pairsFrom(ps []Pair) (out []string) {
	for _, p := range ps {
		out = append(out, p.To)
	}
	return
}

func (m *Model) refocus() { m.cur().resort() }

func (m *Model) setFilter(s string) {
	m.cur().Filter = s
	m.refocus()
}

// targets : la sélection, sinon l'élément sous le curseur.
func (m *Model) targets() []string {
	if t := m.sel.paths(); len(t) > 0 {
		return t
	}
	if e, ok := m.cur().Current(); ok {
		return []string{filepath.Join(m.cur().Path, e.Name)}
	}
	return nil
}

func (m *Model) toggle(p *Panel, e Entry) {
	path := filepath.Join(p.Path, e.Name)
	if _, ok := m.sel[path]; ok {
		delete(m.sel, path)
		return
	}
	if !m.sel.add(path, e) {
		m.warnCovered(p)
	}
}

// warnCovered explique pourquoi on ne peut pas cocher ou décocher ici.
func (m *Model) warnCovered(p *Panel) {
	if c, ok := m.sel.cover(p.Path); ok {
		m.warn("Déjà inclus : le dossier « " + clean(filepath.Base(c)) + " » est sélectionné en entier")
	}
}

// prune oublie les éléments cochés qui ont disparu du dossier relu, et met
// à jour la taille des autres.
func (m *Model) prune(l loadedMsg) {
	if len(m.sel) == 0 {
		return
	}
	now := map[string]Entry{}
	for _, e := range l.ents {
		now[e.Name] = e
	}
	for q := range m.sel {
		if filepath.Dir(q) != l.path {
			continue
		}
		if e, ok := now[filepath.Base(q)]; ok {
			m.sel[q] = e
		} else {
			delete(m.sel, q)
		}
	}
}

// names résume une liste de chemins pour une boîte de dialogue.
func (m *Model) names(paths []string) (out []string) {
	lim := max(3, min(8, m.h-14))
	many := parents(paths) > 1
	for i, p := range paths {
		if i == lim && len(paths) > lim+1 {
			return append(out, fmt.Sprintf("  … et %d autres", len(paths)-lim))
		}
		if many { // venant de plusieurs dossiers : montrer d'où
			out = append(out, "  "+fitLeft(clean(p), min(78, m.w-4)-6))
			continue
		}
		out = append(out, "  "+clean(filepath.Base(p)))
	}
	return
}

// dir interprète un chemin saisi et vérifie que c'est un dossier.
func (m *Model) dir(s string) (string, error) {
	if s == "" {
		return "", fmt.Errorf("chemin vide")
	}
	s = m.expand(s)
	fi, err := os.Stat(s)
	if err != nil {
		return "", frError{err}
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("ce n'est pas un dossier")
	}
	return filepath.Clean(s), nil
}

func (m *Model) expand(s string) string {
	if s == "~" || strings.HasPrefix(s, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			s = h + s[1:]
		}
	}
	if !filepath.IsAbs(s) {
		s = filepath.Join(m.cur().Path, s) + map[bool]string{true: "/"}[strings.HasSuffix(s, "/")]
	}
	return s
}

func (m *Model) open(d Dialog) {
	m.dlgID++
	d.id = m.dlgID
	m.dlg = d
}

func (m *Model) closeDlg() {
	m.dlg = Dialog{}
	if m.stopSize != nil {
		m.stopSize()
		m.stopSize = nil
	}
}

func (m *Model) confirm(title string, lines []string, danger bool, ok func(string) (tea.Cmd, error)) {
	m.open(Dialog{kind: dConfirm, title: title, lines: lines, danger: danger, onOK: ok})
}

func newInput(v string) textinput.Model {
	t := textinput.New()
	t.Prompt = "› "
	t.SetValue(v)
	t.CursorEnd()
	return t
}

func (m *Model) input(title, val string, ok func(string) (tea.Cmd, error)) tea.Cmd {
	d := Dialog{kind: dInput, title: title, onOK: ok}
	d.in[0] = newInput(val)
	cmd := d.in[0].Focus()
	m.open(d)
	return cmd
}

// sizeOf calcule la taille en arrière-plan et l'écrit dans la dernière ligne.
func (m *Model) sizeOf(paths []string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.stopSize = cancel
	id := m.dlg.id
	return func() tea.Msg {
		r := sizeMsg{id: id}
		for _, p := range paths {
			s, f := treeSize(ctx, p)
			r.size += s
			r.files += f
		}
		return r
	}
}

func (m *Model) info() tea.Cmd {
	e, ok := m.cur().Current()
	if !ok {
		return nil
	}
	path := filepath.Join(m.cur().Path, e.Name)
	fi, err := os.Lstat(path)
	if err != nil {
		m.warn(frErr(err))
		return nil
	}
	l := []string{"Dossier : " + clean(m.cur().Path), "Modifié : " + fi.ModTime().Format("02/01/2006 15:04"), "Droits : " + fi.Mode().String()}
	if e.Link {
		to, _ := os.Readlink(path)
		l = append(l, "Lien vers : "+clean(to))
	}
	l = append(l, m.pluginInfo(m.cur().Path, e.Name)...)
	m.open(Dialog{kind: dText, title: clean(e.Name), lines: append(l, "Taille : calcul…")})
	return m.sizeOf([]string{path})
}

func (m *Model) transfer(k Kind) tea.Cmd {
	src := m.targets()
	if len(src) == 0 {
		return nil
	}
	cmd := m.input(fmt.Sprintf("%s de %s vers :", verbs[k][0], plural(len(src), "élément")), withSlash(m.other().Path), func(s string) (tea.Cmd, error) {
		d, err := m.dir(s)
		if err != nil {
			return nil, err
		}
		// Ce qui est déjà dans la destination n'a pas à bouger. Copier
		// uniquement de tels éléments revient à les dupliquer.
		var todo []string
		for _, p := range src {
			if filepath.Dir(p) != d {
				todo = append(todo, p)
			}
		}
		dupli := len(todo) == 0 && k == KCopy
		if len(todo) == 0 && !dupli {
			return nil, fmt.Errorf("les éléments sont déjà dans ce dossier")
		}
		here := len(src) - len(todo)
		src := src
		if !dupli {
			src = todo
		}
		for _, p := range src {
			if err := checkInside(p, d); err != nil {
				return nil, fmt.Errorf("%s : %s", clean(filepath.Base(p)), frErr(err))
			}
		}
		j := &Job{Kind: k, Sources: src, Dest: d}
		run := func() tea.Cmd {
			cmd := m.start(j)
			if here > 0 && !dupli {
				m.say(plural(here, "élément") + " déjà dans la destination, laissé en place")
			}
			return cmd
		}
		if dupli {
			j.Policy = KeepBoth
			return run(), nil
		}
		var dup []string
		seen, twice := map[string]bool{}, false
		for _, p := range src {
			key := strings.ToLower(filepath.Base(p))
			if seen[key] {
				twice = true
			}
			if seen[key] || exists(filepath.Join(d, filepath.Base(p))) {
				dup = append(dup, p)
			}
			seen[key] = true
		}
		if len(dup) == 0 {
			return run(), nil
		}
		l := m.names(dup)
		if twice {
			l = append(l, "", "La sélection contient plusieurs fois le même nom.", "Ces éléments seront numérotés, même avec « Remplacer ».")
		}
		m.open(Dialog{kind: dConflict, title: fmt.Sprintf("%s en double dans la destination", plural(len(dup), "nom")), lines: l, job: j, run: run})
		return nil, nil
	})
	m.dlg.lines = append(m.names(src), "Taille : calcul…")
	return tea.Batch(cmd, m.sizeOf(src))
}

func (m *Model) remove(k Kind) tea.Cmd {
	src := m.targets()
	if len(src) == 0 {
		return nil
	}
	title := fmt.Sprintf("Mettre %s à la corbeille ?", plural(len(src), "élément"))
	if k == KDelete {
		title = fmt.Sprintf("Supprimer DÉFINITIVEMENT %s ?", plural(len(src), "élément"))
	}
	m.confirm(title, append(m.names(src), "Taille : calcul…"), k == KDelete, func(string) (tea.Cmd, error) {
		return m.start(&Job{Kind: k, Sources: src}), nil
	})
	return m.sizeOf(src)
}

func (m *Model) rename() tea.Cmd {
	src := m.targets()
	if len(src) == 0 {
		return nil
	}
	if len(src) == 1 {
		old := filepath.Base(src[0])
		cmd := m.input("Renommer", old, func(s string) (tea.Cmd, error) {
			if err := validName(s); err != nil {
				return nil, err
			}
			if s == old {
				return nil, nil
			}
			return m.doRename([]Pair{{src[0], filepath.Join(filepath.Dir(src[0]), s)}})
		})
		if fi, err := os.Lstat(src[0]); err == nil && !fi.IsDir() {
			stem, _ := splitExt(old)
			m.dlg.in[0].SetCursor(len([]rune(stem)))
		}
		return cmd
	}
	d := Dialog{kind: dRename, title: "Renommer " + plural(len(src), "élément"), paths: src, dirs: map[string]bool{}}
	for _, p := range src {
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
			d.dirs[p] = true
		}
	}
	d.in[0], d.in[1] = newInput(""), newInput("")
	d.focus = 1 // le masque
	cmd := d.in[1].Focus()
	m.open(d)
	return cmd
}

func (m *Model) doRename(ps []Pair) (tea.Cmd, error) {
	if err := RenameBatch(ps); err != nil {
		return nil, frError{err}
	}
	inv := make([]Pair, len(ps))
	for i, p := range ps {
		inv[i] = Pair{p.To, p.From}
	}
	m.undo = append(m.undo, &Undo{Label: "Renommage", Pairs: inv, Rename: true})
	for _, p := range ps {
		m.sizes.touch(p.From, p.To)
	}
	m.sel = Selection{}
	m.say("Renommage : " + plural(len(ps), "élément") + " (u pour annuler)")
	return m.reload(filepath.Base(ps[0].To)), nil
}

func (m *Model) typing() bool {
	return m.dlg.kind == dInput || m.dlg.kind == dFilter || m.dlg.kind == dRename
}

func (m *Model) feed(msg tea.Msg) tea.Cmd {
	d := &m.dlg
	before := d.in[0].Value() + "\x00" + d.in[1].Value()
	var cmd tea.Cmd
	d.in[d.focus], cmd = d.in[d.focus].Update(msg)
	if before != d.in[0].Value()+"\x00"+d.in[1].Value() {
		d.err = ""
		switch d.kind {
		case dFilter:
			m.setFilter(d.in[0].Value())
		case dRename:
			m.replan()
		}
	}
	return cmd
}

func (m *Model) replan() {
	d := &m.dlg
	var err error
	d.err = ""
	find := d.in[0].Value()
	if d.mode == byMask {
		find = ""
	} else if find == "" {
		d.plan = nil
		return
	}
	d.plan, err = PlanRename(d.paths, func(p string) bool { return d.dirs[p] }, find, d.in[1].Value(), d.mode == byRegex)
	if err != nil {
		d.err = err.Error()
	}
}

func withAdminTip(err error) string {
	if denied(err) {
		return err.Error() + ". Échap puis S pour passer en administrateur."
	}
	return err.Error()
}

func (m *Model) accept() tea.Cmd {
	d := &m.dlg
	id, ok := d.id, d.onOK
	cmd, err := ok(d.in[0].Value())
	if err != nil {
		m.dlg.err = withAdminTip(err)
		return nil
	}
	if m.dlg.id == id { // l'action a pu ouvrir une autre boîte
		m.closeDlg()
	}
	return cmd
}

func (m *Model) dialogKey(msg tea.KeyPressMsg) tea.Cmd {
	d, k := &m.dlg, msg.String()
	if k == "esc" || k == "ctrl+c" {
		if d.kind == dFilter {
			m.setFilter("")
		}
		m.closeDlg()
		return nil
	}
	switch d.kind {
	case dConfirm:
		switch k {
		case "enter", "o", "y":
			return m.accept()
		case "n", "q":
			m.closeDlg()
		}
	case dInput:
		switch k {
		case "enter":
			return m.accept()
		case "tab":
			if strings.Contains(d.in[0].Value(), "/") || strings.HasPrefix(d.in[0].Value(), "~") {
				d.in[0].SetValue(m.complete(d.in[0].Value()))
				d.in[0].CursorEnd()
			}
			return nil
		}
		return m.feed(msg)
	case dFilter:
		switch k {
		case "enter":
			m.closeDlg()
			return nil
		case "up":
			m.cur().move(-1)
			return nil
		case "down":
			m.cur().move(1)
			return nil
		}
		return m.feed(msg)
	case dRename:
		switch k {
		case "tab", "shift+tab", "up", "down":
			if d.mode == byMask {
				return nil
			}
			d.in[d.focus].Blur()
			d.focus = 1 - d.focus
			return d.in[d.focus].Focus()
		case "ctrl+r":
			d.mode = (d.mode + 1) % 3
			d.in[d.focus].Blur()
			d.focus = 0
			if d.mode == byMask {
				d.focus = 1
			}
			m.replan()
			return d.in[d.focus].Focus()
		case "enter":
			if d.err != "" {
				return nil
			}
			if len(d.plan) == 0 {
				d.err = "aucun nom ne change"
				return nil
			}
			cmd, err := m.doRename(d.plan)
			if err != nil {
				m.dlg.err = withAdminTip(err)
				return nil
			}
			m.closeDlg()
			return cmd
		}
		return m.feed(msg)
	case dConflict:
		switch k {
		case "up", "k":
			d.sel = max(0, d.sel-1)
		case "down", "j", "tab":
			d.sel = min(2, d.sel+1)
		case "i", "r", "g", "enter":
			if i := strings.Index("irg", k); i >= 0 && k != "enter" {
				d.sel = i
			}
			d.job.Policy = Policy(d.sel)
			run := d.run
			m.closeDlg()
			return run()
		}
	case dSel:
		n := len(d.paths2)
		switch k {
		case "up", "k":
			d.sel = max(0, d.sel-1)
		case "down", "j":
			d.sel = max(0, min(n-1, d.sel+1))
		case "pgup":
			d.sel = max(0, d.sel-m.page())
		case "pgdown":
			d.sel = max(0, min(n-1, d.sel+m.page()))
		case "space", "d", "delete":
			delete(m.sel, d.paths2[d.sel])
			d.paths2 = append(d.paths2[:d.sel:d.sel], d.paths2[d.sel+1:]...)
			d.sel = max(0, min(d.sel, len(d.paths2)-1))
			if len(d.paths2) == 0 {
				m.closeDlg()
			}
		case "enter":
			to := d.paths2[d.sel]
			m.closeDlg()
			return m.cur().load(m.act, filepath.Dir(to), filepath.Base(to), false)
		case "v", "q":
			m.closeDlg()
		}
	case dActions:
		n := len(d.acts)
		switch k {
		case "up", "k":
			d.sel = max(0, d.sel-1)
		case "down", "j":
			d.sel = min(n-1, d.sel+1)
		case "enter", "1", "2", "3", "4", "5", "6", "7", "8", "9":
			i := d.sel
			if k != "enter" {
				i = int(k[0] - '1')
			}
			if i < n {
				a := d.acts[i]
				m.closeDlg()
				return m.runAction(a)
			}
		case "p", "q":
			m.closeDlg()
		}
	case dDup:
		return m.dupKey(k)
	case dFavs:
		n := len(d.paths2)
		switch k {
		case "up", "k":
			d.sel = max(0, d.sel-1)
		case "down", "j":
			d.sel = max(0, min(n-1, d.sel+1))
		case "d", "delete":
			if n > 0 && m.userFavs != "" {
				d.err = "les favoris se modifient en mode normal"
			} else if n > 0 {
				d.paths2 = append(d.paths2[:d.sel:d.sel], d.paths2[d.sel+1:]...)
				d.sel = max(0, min(d.sel, len(d.paths2)-1))
				if err := saveFavs(d.paths2); err != nil {
					d.err = frErr(err)
				}
			}
		case "enter", "1", "2", "3", "4", "5", "6", "7", "8", "9":
			i := d.sel
			if k != "enter" {
				i = int(k[0] - '1')
			}
			if i < n {
				to := d.paths2[i]
				m.closeDlg()
				return m.cur().load(m.act, to, "", false)
			}
		case "b", "q":
			m.closeDlg()
		}
	case dText:
		switch k {
		case "up", "k":
			d.scroll--
		case "down", "j":
			d.scroll++
		case "pgup":
			d.scroll -= m.page()
		case "pgdown", "space":
			d.scroll += m.page()
		case "enter", "q", "?":
			m.closeDlg()
			return nil
		}
		d.scroll = max(0, min(d.scroll, len(d.lines)-m.textRows()))
	}
	return nil
}

// complete complète un chemin de dossier, comme dans un shell.
func (m *Model) complete(s string) string {
	if s == "~" {
		return "~/"
	}
	cut := strings.LastIndex(s, "/") + 1
	base, pre := s[:cut], s[cut:]
	ds, _ := os.ReadDir(m.expand(base))
	common, n := "", 0
	for _, d := range ds {
		name := d.Name()
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(pre)) || (pre == "" && name[0] == '.') {
			continue
		}
		if fi, err := os.Stat(filepath.Join(m.expand(base), name)); err != nil || !fi.IsDir() {
			continue
		}
		if n == 0 {
			common = name
		} else {
			a, b := []rune(common), []rune(name)
			i := 0
			for i < len(a) && i < len(b) && a[i] == b[i] {
				i++
			}
			common = string(a[:i])
		}
		n++
	}
	if n == 1 {
		return base + common + "/"
	}
	if len(common) > len(pre) {
		return base + common
	}
	return s
}

func favFile() (string, error) {
	c, err := os.UserConfigDir()
	return filepath.Join(c, "filou", "favoris"), err
}

func (m *Model) loadFavs() (out []string) {
	f, err := favFile()
	if m.userFavs != "" {
		f, err = m.userFavs, nil
	}
	if err != nil {
		return
	}
	b, _ := os.ReadFile(f)
	for _, l := range strings.Split(string(b), "\n") {
		if filepath.IsAbs(l) {
			out = append(out, l)
		}
	}
	return
}

func saveFavs(l []string) error {
	f, err := favFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(strings.Join(l, "\n")+"\n"), 0o644)
}

func (m *Model) favs() tea.Cmd {
	m.open(Dialog{kind: dFavs, title: "Favoris", paths2: m.loadFavs()})
	return nil
}

func (m *Model) addFav(p string) {
	if m.userFavs != "" {
		m.say("Les favoris se modifient en mode normal")
		return
	}
	l := m.loadFavs()
	for _, x := range l {
		if x == p {
			m.say("Déjà dans les favoris")
			return
		}
	}
	if err := saveFavs(append(l, p)); err != nil {
		m.warn("Favoris : " + frErr(err))
		return
	}
	m.say("Ajouté aux favoris (b pour les ouvrir)")
}
