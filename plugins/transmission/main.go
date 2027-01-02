// Plugin Transmission pour filou : indique si les torrents sont complets.
//
//	transmission --init     écrit la configuration à partir du container Docker
//	transmission            vérifie la connexion et la correspondance des dossiers
//	transmission <dossier>, --actions, --action orphelins <dossier>
//	                        répond à filou (voir PLUGINS.md)
//
// Utilise l'ancien format RPC, compris par Transmission 2.80 à 4.x.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const orphan = "orphelin"

// Volume fait correspondre un dossier du serveur à un dossier du container.
type Volume struct{ Host, Inside string }

type Config struct {
	URL, User, Password string
	Volumes             []Volume
}

type Mark struct {
	Name  string `json:"name"`
	Badge string `json:"badge"`
	Color string `json:"color"`
	Info  string `json:"info"`
}

type Torrent struct {
	ID          int     `json:"id"`
	Name        string  `json:"name"`
	DownloadDir string  `json:"downloadDir"`
	Status      int     `json:"status"`
	Error       int     `json:"error"`
	ErrorString string  `json:"errorString"`
	Left        int64   `json:"leftUntilDone"`
	Size        int64   `json:"sizeWhenDone"`
	Metadata    float64 `json:"metadataPercentComplete"`
	Files       []struct {
		Name string `json:"name"`
		Size int64  `json:"length"`
		Done int64  `json:"bytesCompleted"`
	} `json:"files"`
	Stats []struct {
		Wanted bool `json:"wanted"`
	} `json:"fileStats"`
}

func (t Torrent) complete() bool { return t.Metadata >= 1 && t.Left == 0 }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	file, err := confFile()
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "--init" {
		return initConf(file)
	}
	if len(args) == 1 && args[0] == "--actions" {
		fmt.Println(`[{"id":"orphelins","title":"Cocher les orphelins de ce dossier"}]`)
		return nil
	}
	pick := len(args) == 3 && args[0] == "--action" && args[1] == "orphelins"
	if pick {
		args = args[2:]
	}
	if len(args) > 1 || len(args) == 1 && !filepath.IsAbs(args[0]) {
		return errors.New("usage : transmission [--init | /dossier]")
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("pas encore configuré, lance ~/.config/filou/plugins/transmission --init")
	}
	if err != nil {
		return err
	}
	conf, err := parseConf(string(b))
	if err != nil {
		return fmt.Errorf("%s : %w", file, err)
	}
	c := &Client{conf: conf, http: http.Client{Timeout: 18 * time.Second}}
	if len(args) == 0 {
		return check(c)
	}
	marks, err := c.marks(args[0])
	if err != nil {
		return err
	}
	if pick {
		return json.NewEncoder(os.Stdout).Encode(pickOrphans(marks))
	}
	return json.NewEncoder(os.Stdout).Encode(marks)
}

type Result struct {
	Select  []string `json:"select"`
	Message string   `json:"message"`
}

func pickOrphans(marks []Mark) Result {
	r := Result{Select: []string{}}
	for _, k := range marks {
		if k.Badge == orphan {
			r.Select = append(r.Select, k.Name)
		}
	}
	if len(r.Select) == 0 {
		r.Message = "Aucun orphelin dans ce dossier"
	}
	return r
}

// --- Configuration

func confFile() (string, error) {
	c, err := os.UserConfigDir()
	// Comme filou : ~/.config aussi sous macOS.
	if runtime.GOOS == "darwin" {
		if c = os.Getenv("XDG_CONFIG_HOME"); !filepath.IsAbs(c) {
			var h string
			h, err = os.UserHomeDir()
			c = filepath.Join(h, ".config")
		}
	}
	return filepath.Join(c, "filou", "transmission.conf"), err
}

func parseConf(s string) (Config, error) {
	c := Config{URL: "http://localhost:9091"}
	for i, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok {
			return c, fmt.Errorf("ligne %d illisible", i+1)
		}
		switch k {
		case "url":
			c.URL = v
		case "user":
			c.User = v
		case "password":
			c.Password = v
		case "volume":
			p := strings.Split(v, ":")
			if len(p) < 2 || !path.IsAbs(p[0]) || !path.IsAbs(p[1]) {
				return c, fmt.Errorf("ligne %d : attendu volume = /dossier/serveur:/dossier/container", i+1)
			}
			c.Volumes = append(c.Volumes, Volume{path.Clean(p[0]), path.Clean(p[1])})
		default:
			return c, fmt.Errorf("ligne %d : « %s » inconnu", i+1, k)
		}
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" {
		return c, errors.New("url invalide")
	}
	if strings.Trim(u.Path, "/") == "" {
		c.URL = strings.TrimRight(c.URL, "/") + "/transmission/rpc"
	}
	return c, nil
}

type container struct {
	Name   string
	Mounts []struct{ Source, Destination string }
	Net    struct {
		Ports    map[string][]struct{ HostPort string }
		Networks map[string]struct{ IPAddress string }
	} `json:"NetworkSettings"`
}

func (c container) conf() string {
	addr, note := "localhost:9091", ""
	if p := c.Net.Ports["9091/tcp"]; len(p) > 0 {
		addr = "localhost:" + p[0].HostPort
	} else {
		var ips []string
		for _, n := range c.Net.Networks {
			if n.IPAddress != "" {
				ips = append(ips, n.IPAddress)
			}
		}
		sort.Strings(ips)
		if len(ips) > 0 {
			addr = net.JoinHostPort(ips[0], "9091")
			note = "# Port 9091 non publié : adresse interne du container, qui peut changer.\n"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Plugin Transmission de filou, container « %s »\n%surl = http://%s\n", strings.Trim(c.Name, "/"), note, addr)
	b.WriteString("\n# À remplir si Transmission demande un mot de passe :\nuser =\npassword =\n")
	b.WriteString("\n# Comme dans docker-compose : dossier du serveur, puis dossier du container\n")
	for _, m := range c.Mounts {
		if m.Destination != "/config" && !strings.HasPrefix(m.Destination, "/etc/") {
			fmt.Fprintf(&b, "volume = %s:%s\n", m.Source, m.Destination)
		}
	}
	return b.String()
}

func docker(args ...string) (string, error) {
	var e bytes.Buffer
	c := exec.Command("docker", args...)
	c.Stderr = &e
	b, err := c.Output()
	if err != nil && e.Len() > 0 {
		err = errors.New(strings.TrimSpace(e.String()))
	}
	return string(b), err
}

func initConf(file string) error {
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("%s existe déjà : modifie-le, ou supprime-le avant de relancer --init", file)
	}
	ps, err := docker("ps", "--format", "{{.Names}}\t{{.Image}}")
	if err != nil {
		return fmt.Errorf("docker : %w", err)
	}
	var found []string
	for _, l := range strings.Split(ps, "\n") {
		if name, _, _ := strings.Cut(l, "\t"); strings.Contains(strings.ToLower(l), "transmission") {
			found = append(found, name)
		}
	}
	if len(found) == 0 {
		return errors.New("aucun container Transmission en marche")
	}
	js, err := docker("inspect", found[0])
	if err != nil {
		return fmt.Errorf("docker : %w", err)
	}
	var cs []container
	if err := json.Unmarshal([]byte(js), &cs); err != nil || len(cs) == 0 {
		return errors.New("réponse de docker illisible")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	conf := cs[0].conf()
	if err := os.WriteFile(file, []byte(conf), 0o600); err != nil { // contient un mot de passe
		return err
	}
	if len(found) > 1 {
		fmt.Printf("Plusieurs containers trouvés (%s), j'ai pris le premier.\n", strings.Join(found, ", "))
	}
	fmt.Printf("Configuration écrite dans %s :\n\n%s\nVérifie avec la même commande, sans --init.\n", file, conf)
	return nil
}

// check aide à régler la configuration : connexion, puis dossiers.
func check(c *Client) error {
	ts, home, extra, err := c.torrents()
	if err != nil {
		return err
	}
	done, dirs := 0, map[string]int{}
	for _, t := range ts {
		if t.complete() {
			done++
		}
		dirs[path.Clean(t.DownloadDir)]++
	}
	fmt.Printf("Connecté à %s\n%d torrents, dont %d complets\n\nDossiers :\n", c.conf.URL, len(ts), done)
	for _, d := range []string{home, extra} {
		if d != "" {
			dirs[d] += 0
		}
	}
	var names []string
	for d := range dirs {
		names = append(names, d)
	}
	sort.Strings(names)
	for _, d := range names {
		h, st := c.conf.host(d), "ok"
		if fi, err := os.Stat(h); err != nil || !fi.IsDir() {
			st = "INTROUVABLE ici, ajoute une ligne « volume »"
		}
		fmt.Printf("  %s → %s : %s\n", d, h, st)
	}
	return nil
}

// host traduit un chemin du container en chemin du serveur.
func (c Config) host(p string) string {
	p = path.Clean(p)
	best, out := -1, p
	for _, v := range c.Volumes {
		if rest, ok := under(v.Inside, p); ok && len(v.Inside) > best {
			best, out = len(v.Inside), path.Join(v.Host, rest)
		}
	}
	return out
}

// under dit si p est dans dir (ou est dir), et donne le reste du chemin.
func under(dir, p string) (string, bool) {
	if p == dir {
		return "", true
	}
	return strings.CutPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// --- API

type Client struct {
	conf    Config
	http    http.Client
	session string
}

func (c *Client) call(method string, args, out any) error {
	body, _ := json.Marshal(map[string]any{"method": method, "arguments": args})
	for try := 0; ; try++ {
		req, err := http.NewRequest("POST", c.conf.URL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Transmission-Session-Id", c.session)
		if c.conf.User != "" || c.conf.Password != "" {
			req.SetBasicAuth(c.conf.User, c.conf.Password)
		}
		res, err := c.http.Do(req)
		if err != nil {
			var ue *url.Error
			if errors.As(err, &ue) && ue.Timeout() {
				return errors.New("Transmission ne répond pas (" + c.conf.URL + ")")
			}
			return errors.New("Transmission injoignable (" + c.conf.URL + ")")
		}
		if res.StatusCode == http.StatusConflict && try == 0 { // protection CSRF
			c.session = res.Header.Get("X-Transmission-Session-Id")
			res.Body.Close()
			continue
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case 200:
		case 401:
			return errors.New("utilisateur ou mot de passe refusé")
		case 403:
			return errors.New("accès refusé par Transmission (rpc-whitelist)")
		case 421:
			return errors.New("nom d'hôte refusé par Transmission (rpc-host-whitelist)")
		default:
			return fmt.Errorf("réponse inattendue : HTTP %d", res.StatusCode)
		}
		var r struct {
			Result    string
			Arguments json.RawMessage
		}
		if err := json.NewDecoder(bufio.NewReader(io.LimitReader(res.Body, 256<<20))).Decode(&r); err != nil {
			return errors.New("réponse illisible, l'url est-elle la bonne ?")
		}
		if r.Result != "success" {
			return errors.New("Transmission : " + r.Result)
		}
		return json.Unmarshal(r.Arguments, out)
	}
}

func (c *Client) get(fields []string, ids []int) ([]Torrent, error) {
	args := map[string]any{"fields": fields}
	if ids != nil {
		args["ids"] = ids
	}
	var r struct{ Torrents []Torrent }
	err := c.call("torrent-get", args, &r)
	return r.Torrents, err
}

// torrents donne la liste, le dossier de téléchargement par défaut, et celui
// des téléchargements en cours s'il est distinct.
func (c *Client) torrents() (ts []Torrent, home, extra string, err error) {
	var s struct {
		Home string `json:"download-dir"`
		Dir  string `json:"incomplete-dir"`
		On   bool   `json:"incomplete-dir-enabled"`
	}
	if err := c.call("session-get", map[string]any{"fields": []string{"download-dir", "incomplete-dir", "incomplete-dir-enabled"}}, &s); err != nil {
		return nil, "", "", err
	}
	if s.On && s.Dir != "" {
		extra = path.Clean(s.Dir)
	}
	if s.Home != "" {
		home = path.Clean(s.Home)
	}
	ts, err = c.get([]string{"id", "name", "downloadDir", "status", "error", "errorString", "leftUntilDone", "sizeWhenDone", "metadataPercentComplete"}, nil)
	return ts, home, extra, err
}

// marks décrit les éléments de dir qui viennent d'un torrent.
func (c *Client) marks(dir string) ([]Mark, error) {
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	dir = real(dir)
	ts, home, extra, err := c.torrents()
	if err != nil {
		return nil, err
	}
	out := map[string]Mark{}
	add := func(name string, k Mark) {
		// Transmission ajoute .part aux fichiers en cours.
		for _, n := range []string{name, name + ".part"} {
			if old, ok := out[n]; ok && old.Color != "green" {
				continue // en cas d'homonymes, montrer celui qui n'est pas complet
			}
			k.Name = n
			out[n] = k
		}
	}
	roots := map[string]string{} // éviter de résoudre mille fois le même dossier
	root := func(p string) string {
		r, ok := roots[p]
		if !ok {
			r = real(c.conf.host(p))
			roots[p] = r
		}
		return r
	}
	inside := map[int]string{} // torrents dont on regarde l'intérieur
	var ids []int
	for _, t := range ts {
		places := []string{root(t.DownloadDir)}
		if extra != "" && !t.complete() {
			places = append(places, root(extra))
		}
		for _, base := range places {
			if base == dir {
				add(t.Name, t.mark(t.Size-t.Left, t.Size))
			} else if _, ok := under(path.Join(base, t.Name), dir); ok {
				inside[t.ID] = base
				ids = append(ids, t.ID)
				break
			}
		}
	}
	if len(ids) > 0 {
		full, err := c.get([]string{"id", "name", "status", "error", "errorString", "leftUntilDone", "metadataPercentComplete", "files", "fileStats"}, ids)
		if err != nil {
			return nil, err
		}
		for _, t := range full {
			type sum struct {
				done, size int64
				wanted     bool
			}
			sums := map[string]*sum{}
			for i, f := range t.Files {
				rest, ok := under(dir, path.Join(inside[t.ID], f.Name))
				if !ok || rest == "" {
					continue
				}
				child, _, _ := strings.Cut(rest, "/")
				if sums[child] == nil {
					sums[child] = &sum{}
				}
				if i < len(t.Stats) && t.Stats[i].Wanted {
					s := sums[child]
					s.done, s.size, s.wanted = s.done+f.Done, s.size+f.Size, true
				}
			}
			for child, s := range sums {
				if !s.wanted {
					add(child, Mark{Badge: "exclu", Color: "gray", Info: "non sélectionné dans le torrent"})
					continue
				}
				add(child, t.mark(s.done, s.size))
			}
		}
	}
	places := []string{}
	for _, p := range []string{home, extra} {
		if p != "" {
			places = append(places, root(p))
		}
	}
	for _, t := range ts {
		places = append(places, root(t.DownloadDir))
	}
	orphans, err := c.orphans(dir, ts, places, out, len(ids) > 0)
	if err != nil {
		return nil, err
	}
	for _, n := range orphans {
		out[n] = Mark{Name: n, Badge: orphan, Color: "gray", Info: "absent de Transmission"}
	}
	l := make([]Mark, 0, len(out))
	for _, k := range out {
		l = append(l, k)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
	return l, nil
}

// orphans liste les éléments de dir qu'aucun torrent n'utilise. On s'en sert
// pour décider de supprimer : dans le doute, un élément n'est pas signalé.
func (c *Client) orphans(dir string, ts []Torrent, places []string, known map[string]Mark, inside bool) ([]string, error) {
	// Sans aucun torrent, Transmission vient peut-être de démarrer.
	if len(ts) == 0 {
		return nil, nil
	}
	// Seulement là où Transmission télécharge, pas dans tout le disque.
	covered := false
	for _, p := range places {
		if _, ok := under(p, dir); ok {
			covered = true
		}
	}
	names := map[string]bool{}
	for _, t := range ts {
		names[t.Name] = true
	}
	if !inside {
		// Dossier d'un torrent que Transmission situe ailleurs : on ne sait pas.
		for _, part := range strings.Split(dir, "/") {
			covered = covered && !names[part]
		}
	}
	if !covered {
		return nil, nil
	}
	ds, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil // filou signale déjà les dossiers illisibles
	}
	present, cand := map[string]bool{}, []string{}
	for _, d := range ds {
		n := d.Name()
		present[n] = true
		if _, ok := known[n]; ok || strings.HasPrefix(n, ".") || names[n] || names[strings.TrimSuffix(n, ".part")] {
			continue
		}
		full := path.Join(dir, n)
		if r, err := filepath.EvalSymlinks(full); err == nil {
			full = r
		}
		// Un dossier qui mène à un emplacement de téléchargement n'est pas orphelin.
		used := false
		for _, p := range places {
			if _, ok := under(full, p); ok {
				used = true
				break
			}
		}
		if !used {
			cand = append(cand, n)
		}
	}
	if len(cand) == 0 {
		return nil, nil
	}
	// Le nom affiché d'un torrent peut différer de celui sur le disque : pour
	// les torrents introuvables, vérifier avec leurs vrais noms de fichiers.
	var lost []int
	for _, t := range ts {
		if !present[t.Name] && !present[t.Name+".part"] {
			if _, ok := known[t.Name]; ok {
				lost = append(lost, t.ID)
			}
		}
	}
	real := map[string]bool{}
	if len(lost) > 0 && !inside {
		full, err := c.get([]string{"id", "files"}, lost)
		if err != nil {
			return nil, err
		}
		for _, t := range full {
			for _, f := range t.Files {
				n, _, _ := strings.Cut(f.Name, "/")
				real[n], real[n+".part"] = true, true
			}
		}
	}
	var out []string
	for _, n := range cand {
		if !real[n] {
			out = append(out, n)
		}
	}
	return out, nil
}

// mark décrit une partie d'un torrent (ou le torrent entier).
func (t Torrent) mark(done, size int64) Mark {
	if t.Metadata < 1 {
		return Mark{Badge: "attente", Color: "yellow", Info: "récupère la description du torrent"}
	}
	pct := "100 %"
	if done < size {
		pct = fmt.Sprintf("%d %%", int64(float64(done)/float64(size)*100)) // jamais 100 avant la fin
	}
	k := Mark{Badge: pct, Color: "yellow", Info: "incomplet, " + pct}
	switch {
	case t.Status == 1 || t.Status == 2:
		k.Badge, k.Info = "vérif.", "vérification des données en cours"
	case done >= size:
		k = Mark{Badge: "complet", Color: "green", Info: "complet"}
		if t.Status == 5 || t.Status == 6 {
			k.Info += ", en partage"
		}
	case t.Status == 0:
		k.Color = "red"
		k.Info += ", en pause"
	case t.Status == 3:
		k.Info += ", en file d'attente"
	default:
		k.Info += ", en téléchargement"
	}
	if t.Error != 0 {
		k.Info += " (erreur : " + t.ErrorString + ")"
		if done < size {
			k.Color = "red"
		}
	}
	return k
}
