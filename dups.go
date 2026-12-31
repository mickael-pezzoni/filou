package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
)

// Recherche de fichiers identiques. Pour lire le moins possible, on ne retient
// que les fichiers de même taille, puis ceux dont trois extraits concordent, et
// seuls ceux-là sont lus en entier. Rien n'est annoncé identique sans cela.

// dupMin écarte les petits fichiers : ils ne libèrent rien, et sont souvent
// répétés exprès (affiches, fichiers de programmes...).
const dupMin = 1_000_000

const dupSample = 64 << 10

type dupFile struct {
	Path  string
	Size  int64
	Mtime time.Time
	Links uint64 // au-delà de 1, supprimer ce chemin ne libère rien
	Mark  bool
}

// same dit si le fichier est toujours celui qui a été comparé.
func (f *dupFile) same() bool {
	fi, err := os.Lstat(f.Path)
	return err == nil && fi.Mode().IsRegular() && fi.Size() == f.Size && fi.ModTime().Equal(f.Mtime)
}

// gain est la place libérée en supprimant ce fichier.
func (f *dupFile) gain() int64 {
	if f.Links > 1 {
		return 0
	}
	return f.Size
}

// dupGroup réunit des fichiers identiques ; le premier est celui que l'on
// propose de garder.
type dupGroup []*dupFile

func (g dupGroup) gain() (n int64) {
	for _, f := range g[1:] {
		n += f.gain()
	}
	return
}

type dupStatus struct {
	Seen        int // fichiers parcourus
	Reading     bool
	Done, Total int64
	Found       int
	Start       time.Time // début de la lecture complète
}

type DupSearch struct {
	Roots   []string
	from    string   // dossier affiché au lancement
	real    []string // Roots sans liens symboliques
	Groups  []dupGroup
	Unread  int  // fichiers ou dossiers illisibles
	Stopped bool // interrompue : résultats incomplets
	Running bool // modifié seulement par la boucle d'affichage
	cursor  int
	hidden  bool

	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	st     dupStatus
}

type dupDoneMsg struct {
	s       *DupSearch
	groups  []dupGroup
	unread  int
	stopped bool
}

func newDupSearch(roots []string, hidden bool) *DupSearch {
	s := &DupSearch{Roots: roots, hidden: hidden, Running: true}
	for _, r := range roots {
		if p, err := filepath.EvalSymlinks(r); err == nil {
			r = p
		}
		s.real = append(s.real, r)
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

func (s *DupSearch) status() dupStatus      { s.mu.Lock(); defer s.mu.Unlock(); return s.st }
func (s *DupSearch) set(f func(*dupStatus)) { s.mu.Lock(); f(&s.st); s.mu.Unlock() }

func (s *DupSearch) run() tea.Msg {
	defer s.cancel()
	r := dupDoneMsg{s: s}
	var todo [][]*dupFile
	for _, g := range s.list(&r.unread) {
		if len(g) < 2 {
			continue
		}
		for _, c := range s.split(g, &r.unread, s.sample) {
			todo = append(todo, c)
			s.set(func(st *dupStatus) { st.Total += c[0].Size * int64(len(c)) })
		}
	}
	// Les plus gros d'abord : une recherche interrompue aura trouvé l'essentiel.
	sort.Slice(todo, func(i, j int) bool {
		a, b := todo[i], todo[j]
		if a[0].Size != b[0].Size {
			return a[0].Size > b[0].Size
		}
		return natLess(a[0].Path, b[0].Path)
	})
	s.set(func(st *dupStatus) { st.Reading, st.Start = true, time.Now() })
	for _, c := range todo {
		for _, g := range s.split(c, &r.unread, s.whole) {
			sort.Slice(g, func(i, j int) bool { return keepFirst(g[i], g[j]) })
			r.groups = append(r.groups, g)
			s.set(func(st *dupStatus) { st.Found++ })
		}
	}
	sort.SliceStable(r.groups, func(i, j int) bool { return r.groups[i].gain() > r.groups[j].gain() })
	r.stopped = s.ctx.Err() != nil
	return r
}

// keepFirst : garder de préférence un fichier dont la suppression ne libérerait
// rien, puis le nom le plus court (« film » avant « film (2) »), puis l'ancien.
func keepFirst(a, b *dupFile) bool {
	if x, y := a.Links > 1, b.Links > 1; x != y {
		return x
	}
	if x, y := len(filepath.Base(a.Path)), len(filepath.Base(b.Path)); x != y {
		return x < y
	}
	if !a.Mtime.Equal(b.Mtime) {
		return a.Mtime.Before(b.Mtime)
	}
	return natLess(a.Path, b.Path)
}

// list range les fichiers par taille. Un même fichier accessible par plusieurs
// chemins (lien physique, disque monté deux fois) n'y figure qu'une fois.
func (s *DupSearch) list(unread *int) map[int64][]*dupFile {
	out := map[int64][]*dupFile{}
	seen := map[[2]uint64]bool{}
	mounts := map[uint64]int64{} // type de chaque système de fichiers
	for _, root := range s.real {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			if err != nil {
				*unread++
				return nil
			}
			if p != root && (!s.hidden && strings.HasPrefix(d.Name(), ".") || d.IsDir() && isTrash(p)) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil // disparu entre-temps
			}
			sys, ok := fi.Sys().(*syscall.Stat_t)
			if !ok {
				return nil
			}
			dev := uint64(sys.Dev)
			if d.IsDir() {
				if _, ok := mounts[dev]; !ok {
					mounts[dev] = fsType(p)
				}
				switch mounts[dev] {
				case unix.PROC_SUPER_MAGIC, unix.SYSFS_MAGIC: // fichiers fictifs
					return filepath.SkipDir
				}
				return nil
			}
			s.set(func(st *dupStatus) { st.Seen++ })
			if fi.Size() < dupMin {
				return nil
			}
			id := [2]uint64{dev, sys.Ino}
			if mounts[dev] == unix.FUSE_SUPER_MAGIC {
				id = behindPool(p, id)
			}
			if seen[id] {
				return nil
			}
			seen[id] = true
			out[fi.Size()] = append(out[fi.Size()], &dupFile{Path: p, Size: fi.Size(), Mtime: fi.ModTime(), Links: uint64(sys.Nlink)})
			return nil
		})
	}
	return out
}

// isTrash reconnaît une corbeille, y compris celle d'un autre utilisateur :
// ce qu'elle contient ne doit pas passer pour l'exemplaire à garder.
func isTrash(p string) bool {
	n := filepath.Base(p)
	return strings.HasPrefix(n, ".Trash") || n == "Trash" && exists(filepath.Join(p, "files")) && exists(filepath.Join(p, "info"))
}

func fsType(p string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(p, &st) != nil {
		return 0
	}
	return int64(st.Type)
}

// trueInodes dit si p est sur un disque local ordinaire, où deux fichiers
// distincts ont toujours des numéros distincts. Ce n'est pas garanti sur un
// partage réseau, un regroupement de disques, une superposition ou une clé FAT.
var trueInodes = func(p string) bool {
	switch fsType(p) {
	case unix.EXT4_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.TMPFS_MAGIC,
		unix.F2FS_SUPER_MAGIC, 0x2fc12fc1: // ZFS
		return true
	}
	return false
}

// behindPool identifie le vrai fichier derrière un regroupement de disques
// mergerfs, où il est visible à la fois dans le groupe et sur son disque.
func behindPool(p string, id [2]uint64) [2]uint64 {
	b := make([]byte, 4096)
	n, err := unix.Getxattr(p, "user.mergerfs.fullpath", b)
	if err != nil {
		return id
	}
	fi, err := os.Lstat(strings.TrimRight(string(b[:n]), "\x00"))
	if err != nil {
		return id
	}
	st := fi.Sys().(*syscall.Stat_t)
	return [2]uint64{uint64(st.Dev), st.Ino}
}

type digest [sha256.Size]byte

// split sépare des fichiers selon leur empreinte, et ne garde que les groupes
// d'au moins deux.
func (s *DupSearch) split(g []*dupFile, unread *int, sum func(*dupFile) (digest, error)) (out [][]*dupFile) {
	by := map[digest][]*dupFile{}
	var order []digest
	for _, f := range g {
		if s.ctx.Err() != nil {
			break // les fichiers déjà lus peuvent former un groupe
		}
		h, err := sum(f)
		if s.ctx.Err() != nil {
			break
		}
		if err != nil {
			*unread++
			continue
		}
		if len(by[h]) == 0 {
			order = append(order, h)
		}
		by[h] = append(by[h], f)
	}
	for _, h := range order {
		if len(by[h]) > 1 {
			out = append(out, by[h])
		}
	}
	return
}

// openDup ouvre sans risquer de bloquer si le chemin a changé de nature.
func openDup(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}

// sample lit le début, le milieu et la fin.
func (s *DupSearch) sample(f *dupFile) (d digest, err error) {
	r, err := openDup(f.Path)
	if err != nil {
		return d, err
	}
	defer r.Close()
	h, b := sha256.New(), make([]byte, dupSample)
	for _, at := range []int64{0, f.Size / 2, f.Size - dupSample} {
		if _, err := r.ReadAt(b, at); err != nil {
			return d, err
		}
		h.Write(b)
	}
	return digest(h.Sum(nil)), nil
}

func (s *DupSearch) whole(f *dupFile) (d digest, err error) {
	var n int64
	// Un fichier abandonné en route compte comme lu dans l'avancement.
	defer func() { s.set(func(st *dupStatus) { st.Done += f.Size - n }) }()
	r, err := openDup(f.Path)
	if err != nil {
		return d, err
	}
	defer r.Close()
	h, b := sha256.New(), make([]byte, 1<<20)
	for {
		if s.ctx.Err() != nil {
			return d, s.ctx.Err()
		}
		k, err := r.Read(b)
		h.Write(b[:k])
		n += int64(k)
		s.set(func(st *dupStatus) { st.Done += int64(k) })
		if err == io.EOF {
			break
		}
		if err != nil {
			return d, err
		}
	}
	if n != f.Size || !f.same() {
		return d, errors.New("modifié pendant la lecture")
	}
	return digest(h.Sum(nil)), nil
}

// refresh oublie ce qui a disparu ou changé depuis la recherche.
func (s *DupSearch) refresh() { s.drop(stale(s.files())) }

func stale(files []*dupFile) map[*dupFile]bool {
	out := map[*dupFile]bool{}
	for _, f := range files {
		if !f.same() {
			out[f] = true
		}
	}
	return out
}

func (s *DupSearch) drop(out map[*dupFile]bool) {
	var cur *dupFile
	if fs := s.files(); s.cursor < len(fs) {
		cur = fs[s.cursor]
	}
	var gs []dupGroup
	for _, g := range s.Groups {
		var k dupGroup
		for _, f := range g {
			if !out[f] {
				k = append(k, f)
			}
		}
		if len(k) > 1 {
			if k.full() {
				k[0].Mark = false
			}
			gs = append(gs, k)
		}
	}
	s.Groups = gs
	fs := s.files()
	for i, f := range fs {
		if f == cur {
			s.cursor = i
		}
	}
	s.cursor = max(0, min(s.cursor, len(fs)-1))
}

type dupStaleMsg struct {
	s   *DupSearch
	out map[*dupFile]bool
}

// check relit l'état des fichiers trouvés sans bloquer l'affichage.
func (s *DupSearch) check() tea.Cmd {
	files := s.files()
	return func() tea.Msg { return dupStaleMsg{s, stale(files)} }
}

// full dit si tous les exemplaires sont cochés, ce qui ne doit jamais arriver.
func (g dupGroup) full() bool {
	for _, f := range g {
		if !f.Mark {
			return false
		}
	}
	return true
}

func (s *DupSearch) files() (out []*dupFile) {
	for _, g := range s.Groups {
		out = append(out, g...)
	}
	return
}

func (s *DupSearch) marked() (paths []string, gain int64) {
	for _, f := range s.files() {
		if f.Mark {
			paths = append(paths, f.Path)
			gain += f.gain()
		}
	}
	return
}

func (s *DupSearch) gain() (n int64) {
	for _, g := range s.Groups {
		n += g.gain()
	}
	return
}

// toggle coche ou décoche f, en laissant toujours un exemplaire.
func (s *DupSearch) toggle(f *dupFile) error {
	f.Mark = !f.Mark
	for _, g := range s.Groups {
		if g.full() {
			f.Mark = false
			return errors.New("garde au moins un exemplaire")
		}
	}
	return nil
}

// markAll coche tout sauf un exemplaire par groupe, ou décoche tout si c'est
// déjà fait. Ce qui ne libérerait rien n'est pas coché.
func (s *DupSearch) markAll() {
	all := true
	for _, g := range s.Groups {
		for i, f := range g {
			all = all && f.Mark == (i > 0 && f.gain() > 0)
		}
	}
	for _, g := range s.Groups {
		for i, f := range g {
			f.Mark = !all && i > 0 && f.gain() > 0
		}
	}
}

// guard renvoie la vérification faite juste avant de supprimer chaque fichier :
// un exemplaire non coché doit toujours exister, à part.
func (s *DupSearch) guard() func(string) error {
	type pair struct {
		f    dupFile
		keep []dupFile
	}
	m := map[string]pair{}
	for _, g := range s.Groups {
		var keep []dupFile
		for _, f := range g {
			if !f.Mark {
				keep = append(keep, *f)
			}
		}
		for _, f := range g {
			if f.Mark {
				m[f.Path] = pair{*f, keep}
			}
		}
	}
	return func(p string) error {
		x, ok := m[p]
		if !ok || !x.f.same() {
			return errors.New("modifié depuis la recherche, laissé en place")
		}
		// Un dossier remplacé depuis par un lien peut mener deux chemins au même
		// fichier, d'où la comparaison refaite ici.
		me, err := os.Stat(p)
		if err != nil {
			return err
		}
		err = errors.New("l'autre exemplaire a changé ou disparu, laissé en place")
		for _, k := range x.keep {
			sure := make(chan bool, 1)
			if e := timely(func() error {
				fi, e := os.Stat(k.Path)
				if e != nil {
					return e
				}
				if !k.same() {
					return errors.New("l'autre exemplaire a changé, laissé en place")
				}
				if os.SameFile(me, fi) {
					return errSameFile
				}
				sure <- trueInodes(k.Path)
				return nil
			}); e != nil {
				err = e
				continue
			}
			if <-sure && trueInodes(p) {
				return nil
			}
			fatal, e := probe(p, k.Path)
			if e == nil || fatal {
				return e
			}
			err = e
		}
		return err
	}
}

var errSameFile = errors.New("c'est le même fichier que l'autre exemplaire, laissé en place")

// timely n'attend pas sans fin un serveur qui ne répond plus.
func timely(f func() error) error {
	c := make(chan error, 1)
	go func() { c <- f() }()
	select {
	case err := <-c:
		return err
	case <-time.After(10 * time.Second):
		return errors.New("l'autre exemplaire ne répond pas, laissé en place")
	}
}

// probe vérifie que p et keep ne sont pas un seul fichier vu par deux chemins :
// renommer l'un un instant ferait alors disparaître l'autre. Le nom provisoire
// reste lisible, au cas où la machine s'arrêterait à ce moment-là. Une erreur
// fatale concerne p : inutile d'essayer un autre exemplaire.
func probe(p, keep string) (fatal bool, err error) {
	// Ouvrir plutôt que consulter : un disque réseau peut répondre de mémoire.
	open := func() error {
		r, err := openDup(keep)
		if err == nil {
			r.Close()
		}
		return err
	}
	if err := timely(open); err != nil {
		return false, err
	}
	const mark = ".filou-verif"
	name := filepath.Base(p)
	if n := 255 - len(mark); len(name) > n { // limite des systèmes de fichiers
		name = strings.ToValidUTF8(name[:n], "")
	}
	tmp := filepath.Join(filepath.Dir(p), name+mark)
	if err := renameNoReplace(p, tmp); err != nil {
		return true, err
	}
	err = timely(open)
	if e := renameNoReplace(tmp, p); e != nil {
		return true, fmt.Errorf("renommé en « %s » : %w", filepath.Base(tmp), e)
	}
	if errors.Is(err, fs.ErrNotExist) {
		err = errSameFile
	}
	return false, err
}

// --- Interface ---

func (m *Model) searching() bool { return m.dup != nil && m.dup.Running }

// dups ouvre la recherche en cours ou les derniers résultats, sinon en lance une.
func (m *Model) dups() tea.Cmd {
	if m.searching() || m.dup != nil && len(m.dup.Groups) > 0 && !m.dirChecked() && m.dup.covers(m.cur().Path) {
		m.open(Dialog{kind: dDup, title: "Fichiers en double"})
		if m.dup.Running {
			return nil
		}
		return m.dup.check()
	}
	return m.newDups()
}

// covers dit si dir fait partie des dossiers fouillés, ou si la recherche a été
// lancée de là.
func (s *DupSearch) covers(dir string) bool {
	if dir == s.from {
		return true
	}
	for _, r := range append(s.real[:len(s.real):len(s.real)], s.Roots...) {
		if dir == r || strings.HasPrefix(dir, withSlash(r)) {
			return true
		}
	}
	return false
}

func (m *Model) dirChecked() bool {
	for _, e := range m.sel {
		if e.Dir {
			return true
		}
	}
	return false
}

// newDups cherche dans la sélection si elle contient un dossier, sinon dans le
// dossier affiché.
func (m *Model) newDups() tea.Cmd {
	roots := []string{m.cur().Path}
	if m.dirChecked() {
		if ps := m.sel.paths(); len(ps) > 0 { // les dossiers ont pu disparaître
			roots = ps
		}
		// Ces coches ont servi : les garder ferait courir le risque de
		// supprimer les dossiers entiers ensuite.
		m.sel = Selection{}
	}
	return m.search(roots, m.cur().Path)
}

func (m *Model) search(roots []string, from string) tea.Cmd {
	m.dup = newDupSearch(roots, m.cur().Hidden)
	m.dup.from = from
	m.status = ""
	m.open(Dialog{kind: dDup, title: "Fichiers en double"})
	return tea.Batch(m.dup.run, m.startTick())
}

func (m *Model) dupDone(r dupDoneMsg) {
	s := r.s
	if s != m.dup {
		return
	}
	s.Groups, s.Unread, s.Stopped, s.Running = r.groups, r.unread, r.stopped, false
	if m.dlg.kind == dDup {
		return
	}
	if len(s.Groups) == 0 {
		m.say("Aucun fichier en double")
		return
	}
	m.say(fmt.Sprintf("%s en double, %s à récupérer (f pour voir)", plural(len(s.Groups), "fichier"), human(s.gain())))
}

func (m *Model) dupKey(k string) tea.Cmd {
	d, s := &m.dlg, m.dup
	d.err = ""
	switch k {
	case "f", "q":
		m.closeDlg()
		return nil
	case "x":
		if s.Running {
			s.cancel()
		}
		return nil
	case "r":
		if !s.Running {
			return m.search(s.Roots, s.from)
		}
		return nil
	case "n":
		if !s.Running {
			return m.newDups()
		}
		return nil
	}
	fs := s.files()
	if s.Running || len(fs) == 0 {
		return nil
	}
	n := len(fs)
	step := max(1, m.dupRows()-1)
	switch k {
	case "up", "k":
		s.cursor--
	case "down", "j":
		s.cursor++
	case "pgup":
		s.cursor -= step
	case "pgdown":
		s.cursor += step
	case "home":
		s.cursor = 0
	case "end", "G":
		s.cursor = n - 1
	case "space", "insert":
		if err := s.toggle(fs[s.cursor]); err != nil {
			d.err = err.Error()
		} else {
			s.cursor++
		}
	case "a":
		s.markAll()
	case "enter":
		p := fs[s.cursor].Path
		m.closeDlg()
		return m.cur().load(m.act, filepath.Dir(p), filepath.Base(p), false)
	case "d", "delete":
		m.dupRemove(KTrash)
	case "D", "shift+delete":
		m.dupRemove(KDelete)
	}
	s.cursor = max(0, min(s.cursor, n-1))
	return nil
}

func (m *Model) dupRemove(k Kind) {
	src, gain := m.dup.marked()
	if len(src) == 0 {
		m.dlg.err = "coche d'abord les exemplaires en trop (Espace, ou a pour tous)"
		return
	}
	title := fmt.Sprintf("Mettre %s à la corbeille ?", plural(len(src), "exemplaire"))
	l := append(m.names(src), "")
	if k == KDelete {
		title = fmt.Sprintf("Supprimer DÉFINITIVEMENT %s ?", plural(len(src), "exemplaire"))
		l = append(l, human(gain)+" libérés.")
	} else {
		l = append(l, human(gain)+" à récupérer, une fois la corbeille vidée.")
	}
	l = append(l, "Un exemplaire de chaque fichier est gardé.")
	guard := m.dup.guard()
	m.confirm(title, l, k == KDelete, func(string) (tea.Cmd, error) {
		sel := m.sel // ces coches-là ne sont pas concernées
		cmd := m.start(&Job{Kind: k, Sources: src, guard: guard})
		m.sel = sel
		return cmd, nil
	})
}

// dupProgress décrit l'avancement en une ligne de w colonnes au plus.
func (m *Model) dupProgress(w int) string {
	st := m.dup.status()
	if !st.Reading {
		return fmt.Sprintf("%s…", plural(st.Seen, "fichier parcouru"))
	}
	f := 1.0
	if st.Total > 0 {
		f = min(1, float64(st.Done)/float64(st.Total))
	}
	s := gauge(f, max(8, min(30, w/3)), cGood) + sTitle.Render(fmt.Sprintf("  %d %%", int(f*100)))
	if el := time.Since(st.Start).Seconds(); el > 1 && st.Done > 0 {
		sp := float64(st.Done) / el
		left := time.Duration(max(0, float64(st.Total-st.Done))/sp) * time.Second
		s += sDim.Render(fmt.Sprintf("  %s/s  reste %s", human(int64(sp)), left.Round(time.Second)))
	}
	return s
}

func (m *Model) dupRows() int { return max(1, m.h-12) }

// dupLines dessine le contenu de la boîte et la liste des touches.
func (m *Model) dupLines(in int) (l []string, keys string) {
	s := m.dup
	where := fitLeft(clean(tilde(s.Roots[0])), in-10)
	if len(s.Roots) > 1 {
		where = plural(len(s.Roots), "emplacement")
	}
	l = append(l, sDim.Render(fit("Dans "+where, in)))
	if s.Running {
		t := "Lecture complète des candidats, pour être sûr :"
		st := s.status()
		if !st.Reading {
			t = "Recherche des fichiers de même taille :"
		}
		l = append(l, "", fit(t, in), fit(m.dupProgress(in), in))
		if st.Found > 0 {
			l = append(l, fit(plural(st.Found, "fichier")+" en double pour l'instant", in))
		}
		return l, "x arrêter et voir   Échap continuer en arrière-plan"
	}
	note := ""
	if s.Stopped {
		note += " · recherche interrompue"
	}
	if s.Unread > 0 {
		note += " · " + plural(s.Unread, "élément illisible")
	}
	if len(s.Groups) == 0 {
		return append(l, "", fit("Aucun fichier en double de plus de 1 Mo"+note+".", in)), "r relancer   n chercher ici   Échap fermer"
	}
	paths, gain := s.marked()
	sum := fmt.Sprintf("%s en double, %s à récupérer", plural(len(s.Groups), "fichier"), human(s.gain()))
	if len(paths) > 0 {
		sum = sMark.Render(fmt.Sprintf("%s, %s", plural(len(paths), "coché"), human(gain))) + " sur " + human(s.gain())
	}
	l = append(l, fit(sum+sBad.Render(note), in))

	var body []string
	at, n := 0, 0
	for _, g := range s.Groups {
		body = append(body, fit(sTitle.Render(human(g[0].Size))+sDim.Render(fmt.Sprintf(" × %d", len(g))), in))
		for _, f := range g {
			chk, tail := "  ", ""
			if f.Mark {
				chk = "✓ "
			}
			if f.Links > 1 {
				tail = "  lié ailleurs"
			}
			p := clean(tilde(f.Path))
			if r, ok := strings.CutPrefix(f.Path, withSlash(s.real[0])); ok && len(s.Roots) == 1 {
				p = clean(r)
			}
			t := "  " + chk + fitLeft(p, in-4-ansi.StringWidth(tail))
			switch {
			case n == s.cursor:
				at = len(body)
				t = sCursor.Render(fit(t+tail, in))
			case f.Mark:
				t = sMark.Render(fit(t+tail, in))
			default:
				t = fit(t+sDim.Render(tail), in)
			}
			body = append(body, t)
			n++
		}
	}
	rows := m.dupRows()
	top := max(0, min(at-rows/2, len(body)-rows))
	l = append(l, body[top:min(len(body), top+rows)]...)
	keys = "Espace cocher  a tous sauf un  d corbeille  D supprimer  Entrée y aller"
	if in >= 100 {
		keys += "  r relancer  n chercher ici"
	}
	return l, keys
}
