package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"syscall"

	tea "charm.land/bubbletea/v2"
)

// Mode administrateur : filou se relance lui-même avec sudo, au même endroit
// et avec la même sélection. Quitter ce second filou ramène au premier, qui
// n'a jamais eu les droits root. C'est sudo qui demande le mot de passe.

var isRoot bool // renseigné dans main

// adminState est ce que le filou normal transmet à celui lancé par sudo.
type adminState struct {
	Dirs   [2]string
	Active int
	Sel    []string
	Favs   string // favoris de l'utilisateur, en lecture seule
}

type adminMsg struct {
	err  error
	file string
}

// frError garde l'erreur d'origine derrière son texte français.
type frError struct{ err error }

func (e frError) Error() string { return frErr(e.err) }
func (e frError) Unwrap() error { return e.err }

func denied(err error) bool { return !isRoot && errors.Is(err, fs.ErrPermission) }

// askAdmin propose de passer en administrateur, le panneau actif sur dir.
func (m *Model) askAdmin(title, dir string) {
	if isRoot {
		m.say("Tu es déjà administrateur")
		return
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		m.warn("sudo n'est pas installé sur cette machine")
		return
	}
	m.confirm(title, []string{
		"Continuer en administrateur avec sudo ?",
		"",
		"sudo te demandera ton mot de passe, filou ne le voit pas.",
		"Tu auras tous les droits jusqu'à ce que tu quittes avec q.",
	}, true, func(string) (tea.Cmd, error) { return m.runAdmin(dir) })
}

func (m *Model) runAdmin(dir string) (tea.Cmd, error) {
	st := adminState{Dirs: [2]string{m.p[0].Path, m.p[1].Path}, Active: m.act, Sel: m.sel.paths()}
	st.Dirs[m.act] = dir
	if len(st.Sel) == 0 {
		st.Sel = m.denied
	}
	st.Favs, _ = favFile()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "filou-*.json") // lisible par l'utilisateur seul
	if err != nil {
		return nil, frError{err}
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(f.Name())
		return nil, frError{err}
	}
	c := exec.Command("sudo", "-p", "\n[filou] Mot de passe de %p pour passer en administrateur : ", "--", exe, "--admin", f.Name())
	return tea.ExecProcess(c, func(err error) tea.Msg { return adminMsg{err, f.Name()} }), nil
}

func (m *Model) adminDone(msg adminMsg) tea.Cmd {
	os.Remove(msg.file)
	if msg.err != nil {
		m.warn("Mode administrateur non ouvert : mot de passe refusé, annulé, ou compte sans droit sudo")
		return nil
	}
	m.denied = nil
	m.sizes.expire(0)
	m.say("Retour au mode normal")
	return m.reload("")
}

// adminModel construit le filou lancé par sudo.
func adminModel(file string) (*Model, error) {
	if !isRoot {
		return nil, errors.New("--admin est réservé à filou lui-même, utilise la touche S")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var st adminState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	// Corbeille et réglages de root, pour ne pas laisser de fichiers
	// appartenant à root dans le dossier personnel de l'utilisateur.
	if u, err := user.LookupId("0"); err == nil {
		os.Setenv("HOME", u.HomeDir)
	}
	os.Unsetenv("XDG_DATA_HOME")
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Unsetenv("XDG_STATE_HOME")
	for i, d := range st.Dirs {
		for d != "/" {
			if _, err := os.ReadDir(d); err == nil {
				break
			}
			d = filepath.Dir(d)
		}
		st.Dirs[i] = d
	}
	m := newModel(st.Dirs[0], st.Dirs[1])
	m.act = st.Active & 1
	m.userFavs = st.Favs
	for _, p := range st.Sel {
		if e, err := stat(p); err == nil {
			m.sel.add(p, e)
		}
	}
	return m, nil
}

func stat(p string) (Entry, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return Entry{}, err
	}
	return newEntry(filepath.Dir(p), fi), nil
}

// likeParent donne à un dossier créé par root le propriétaire de son parent.
func likeParent(p string) {
	if !isRoot {
		return
	}
	if fi, err := os.Stat(filepath.Dir(p)); err == nil {
		if s, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Lchown(p, int(s.Uid), int(s.Gid))
		}
	}
}
