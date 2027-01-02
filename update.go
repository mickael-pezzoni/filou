package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// « filou update » remplace filou et les plugins officiels installés par ceux
// de la dernière version publiée. Tout est téléchargé et vérifié avec
// SHA256SUMS avant le premier remplacement. Seul le remplacement de filou
// passe par sudo, et seulement si son dossier n'est pas modifiable.

const releases = "https://github.com/mickael-pezzoni/filou/releases"

type updater struct {
	url     string // page des versions publiées
	version string // version en cours
	exe     string
	plugins string // dossier des plugins
	out     io.Writer
	client  *http.Client
	sudo    func(ctx context.Context, t update) error
}

// update est un fichier vérifié, prêt à remplacer dst.
type update struct{ label, tmp, dst, sum string }

var errNoAsset = errors.New("fichier absent de la version publiée")

func runUpdate(ctx context.Context) error {
	if isRoot && os.Getenv("SUDO_USER") != "" {
		return errors.New("lance « filou update » sans sudo, sinon tes plugins ne seraient pas trouvés. Le mot de passe sera demandé si besoin")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// Sous macOS, le chemin peut être un lien : remplacer sa cible.
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	u := updater{
		url: releases, version: strings.TrimSpace(version), exe: exe, plugins: pluginDir(),
		out: os.Stdout, client: &http.Client{Transport: t}, sudo: sudoInstall,
	}
	return u.run(ctx)
}

func (u *updater) run(ctx context.Context) error {
	latest, sums, err := u.latest(ctx)
	if err != nil {
		return fmt.Errorf("impossible de lire la dernière version : %w", err)
	}
	cmp, err := compareVersions(u.version, latest)
	if err != nil {
		return err
	}
	if cmp > 0 {
		fmt.Fprintf(u.out, "filou %s est plus récent que la dernière version publiée (%s), rien n'est changé.\n", u.version, latest)
		return nil
	}

	var todo []update
	defer func() {
		for _, t := range todo {
			os.Remove(t.tmp) // sans effet si le fichier a été installé
		}
	}()
	// prepare télécharge asset s'il diffère du fichier installé.
	prepare := func(label, asset, dst string) error {
		want := sums[asset]
		if want == "" {
			return errNoAsset
		}
		have, err := fileSum(dst)
		if err != nil {
			return err
		}
		if have == want {
			fmt.Fprintln(u.out, label, ": à jour")
			return nil
		}
		fmt.Fprintln(u.out, label, ": téléchargement…")
		tmp, err := u.download(ctx, u.url+"/download/v"+latest+"/"+asset, want, filepath.Dir(dst))
		if err != nil {
			return fmt.Errorf("%s : %w", label, err)
		}
		todo = append(todo, update{label, tmp, dst, want})
		return nil
	}

	suffix := "-" + runtime.GOOS + "-" + runtime.GOARCH
	if err := prepare("filou "+latest, "filou"+suffix, u.exe); err != nil {
		if errors.Is(err, errNoAsset) {
			return fmt.Errorf("pas de version publiée pour cette machine (%s %s)", runtime.GOOS, runtime.GOARCH)
		}
		return err
	}
	for _, pl := range findPlugins(u.plugins) {
		label := "Plugin " + pl.name
		id := officialPlugin(pl.path)
		if id == "" {
			fmt.Fprintln(u.out, label, ": pas un plugin publié par filou, laissé tel quel")
			continue
		}
		dst, err := filepath.EvalSymlinks(pl.path) // remplacer la cible, pas le lien
		if err != nil {
			return err
		}
		err = prepare(label, "filou-plugin-"+id+suffix, dst)
		if errors.Is(err, errNoAsset) {
			fmt.Fprintln(u.out, label, ": absent de cette version, laissé tel quel")
		} else if err != nil {
			return err
		}
	}

	// filou d'abord : si sudo est refusé, rien n'a changé. Ensuite, un plugin
	// en échec n'empêche pas de mettre à jour les autres.
	var failed error
	for _, t := range todo {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := u.install(ctx, t); err != nil {
			err = fmt.Errorf("%s non installé : %s", t.label, frErr(err))
			if t.dst == u.exe {
				return err
			}
			failed = errors.Join(failed, err)
			continue
		}
		fmt.Fprintln(u.out, t.label, ": installé")
	}
	if failed != nil {
		return failed
	}
	if len(todo) > 0 {
		fmt.Fprintln(u.out, "Terminé. Si filou est ouvert ailleurs, relance-le.")
	}
	return nil
}

// latest renvoie le numéro de la dernière version et les empreintes de ses
// fichiers. Le numéro est lu dans la redirection de GitHub, sans passer par
// son API, limitée en nombre d'appels.
func (u *updater) latest(ctx context.Context) (string, map[string]string, error) {
	c := *u.client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.url+"/latest", nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", nil, err
	}
	resp.Body.Close()
	_, v, ok := strings.Cut(resp.Header.Get("Location"), "/releases/tag/v")
	if !ok {
		return "", nil, fmt.Errorf("réponse inattendue de GitHub (%s)", resp.Status)
	}
	if _, err := parseVersion(v); err != nil {
		return "", nil, err
	}
	var b bytes.Buffer
	if err := u.get(ctx, u.url+"/download/v"+v+"/SHA256SUMS", &b); err != nil {
		return "", nil, err
	}
	sums := map[string]string{}
	for s := bufio.NewScanner(&b); s.Scan(); {
		if f := strings.Fields(s.Text()); len(f) == 2 {
			sums[f[1]] = f[0]
		}
	}
	return v, sums, nil
}

func (u *updater) get(ctx context.Context, url string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("réponse inattendue de GitHub (%s)", resp.Status)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// download enregistre url dans un fichier temporaire, à côté de sa destination
// si possible pour que le remplacement soit instantané.
func (u *updater) download(ctx context.Context, url, want, dir string) (_ string, err error) {
	f, err := os.CreateTemp(dir, ".filou-update-*")
	if err != nil {
		if f, err = os.CreateTemp("", "filou-update-*"); err != nil {
			return "", err
		}
	}
	defer func() {
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	if err := u.get(ctx, url, io.MultiWriter(f, h)); err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return "", errors.New("fichier téléchargé abîmé, rien n'est changé")
	}
	if err := f.Chmod(0o755); err != nil {
		return "", err
	}
	return f.Name(), f.Sync()
}

func (u *updater) install(ctx context.Context, t update) error {
	if filepath.Dir(t.tmp) == filepath.Dir(t.dst) {
		err := os.Rename(t.tmp, t.dst)
		if t.dst != u.exe || !errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	if t.dst != u.exe || isRoot {
		return fmt.Errorf("%s n'est pas modifiable", filepath.Dir(t.dst))
	}
	fmt.Fprintln(u.out, filepath.Dir(t.dst), "est protégé, sudo va demander ton mot de passe.")
	return u.sudo(ctx, t)
}

// sudoInstall copie d'abord à côté de dst, pour ne jamais laisser un filou
// incomplet si la copie est interrompue. L'empreinte est revérifiée sur cette
// copie, car le fichier temporaire restait modifiable pendant la saisie du mot
// de passe.
func sudoInstall(ctx context.Context, t update) error {
	if _, err := exec.LookPath("sudo"); err != nil {
		return errors.New("sudo n'est pas installé sur cette machine")
	}
	c := exec.CommandContext(ctx, "sudo", "-p", "[filou] Mot de passe de %p : ", "--", "sh", "-c",
		`install -m 755 "$1" "$2.new" && [ "$(`+sha256Cmd+` < "$2.new" | cut -c1-64)" = "$3" ] && mv -f "$2.new" "$2" || { rm -f "$2.new"; exit 1; }`, "sh", t.tmp, t.dst, t.sum)
	// Pas de SIGKILL : sudo doit pouvoir rétablir l'affichage du terminal.
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	c.WaitDelay = 3 * time.Second
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return errors.New("sudo refusé, annulé ou en échec")
	}
	return nil
}

// officialPlugin renvoie le nom d'origine d'un plugin publié avec filou, quel
// que soit le nom du fichier, ou "". Ceux qui sont compilés à la main, donc
// peut-être modifiés, sont écartés : seule la CI utilise -trimpath.
func officialPlugin(path string) string {
	bi, err := buildinfo.ReadFile(path)
	if err != nil {
		return ""
	}
	id, ok := strings.CutPrefix(bi.Path, "filou/plugins/")
	if !ok || !slices.Contains(bi.Settings, debug.BuildSetting{Key: "-trimpath", Value: "true"}) {
		return ""
	}
	return id
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func parseVersion(s string) (v [3]int, err error) {
	parts := strings.Split(s, ".")
	if len(parts) != len(v) {
		return v, fmt.Errorf("numéro de version illisible : %q", s)
	}
	for i, p := range parts {
		if v[i], err = strconv.Atoi(p); err != nil {
			return v, fmt.Errorf("numéro de version illisible : %q", s)
		}
	}
	return v, nil
}

func compareVersions(a, b string) (int, error) {
	x, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	y, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] - y[i], nil
		}
	}
	return 0, nil
}
