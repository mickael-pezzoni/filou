package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// updateServer imite les pages de versions de GitHub.
func updateServer(t *testing.T, tag string, files map[string]string) string {
	var sums strings.Builder
	for n, c := range files {
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(c)), n)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v"+tag, http.StatusFound)
	})
	mux.HandleFunc("/releases/download/v"+tag+"/{name}", func(w http.ResponseWriter, r *http.Request) {
		n := r.PathValue("name")
		if n == "SHA256SUMS" {
			fmt.Fprint(w, sums.String())
		} else if c, ok := files[n]; ok {
			fmt.Fprint(w, strings.TrimPrefix(c, "abîmé"))
		} else {
			http.NotFound(w, r)
		}
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s.URL + "/releases"
}

func newUpdater(t *testing.T, url, current string) (*updater, *bytes.Buffer) {
	d := t.TempDir()
	exe, plugins := filepath.Join(d, "filou"), filepath.Join(d, "plugins")
	os.WriteFile(exe, []byte("ancien"), 0o755)
	os.Mkdir(plugins, 0o755)
	out := &bytes.Buffer{}
	return &updater{url: url, version: current, exe: exe, plugins: plugins, out: out, client: http.DefaultClient,
		sudo: func(context.Context, update) error { t.Error("sudo inattendu"); return nil }}, out
}

func content(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func buildPlugin(t *testing.T, out string, flags ...string) {
	t.Helper()
	args := append([]string{"build", "-o", out}, flags...)
	if b, err := exec.Command("go", append(args, "./plugins/transmission")...).CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
}

// Un plugin absent de la version publiée ne bloque pas la mise à jour.
func TestUpdatePluginAbsent(t *testing.T) {
	u, out := newUpdater(t, updateServer(t, "0.10.0", map[string]string{"filou-" + runtime.GOOS + "-" + runtime.GOARCH: "neuf"}), "0.9.0")
	pl := filepath.Join(u.plugins, "ancien")
	buildPlugin(t, pl, "-trimpath")
	before := content(t, pl)
	if err := u.run(t.Context()); err != nil || content(t, u.exe) != "neuf" || content(t, pl) != before {
		t.Fatal(err, out)
	}
}

func TestUpdate(t *testing.T) {
	arch := "-" + runtime.GOOS + "-" + runtime.GOARCH
	url := updateServer(t, "0.10.0", map[string]string{"filou" + arch: "neuf", "filou-plugin-transmission" + arch: "plugin neuf"})
	u, out := newUpdater(t, url, "0.9.0")
	script(t, u.plugins, "perso", "echo\n")
	perso := content(t, filepath.Join(u.plugins, "perso"))
	// Un vrai plugin officiel, renommé et installé par un lien.
	real := filepath.Join(t.TempDir(), "cible")
	buildPlugin(t, real, "-trimpath", "-ldflags", "-s -w")
	local := filepath.Join(u.plugins, "local") // compilé à la main : à garder
	buildPlugin(t, local)
	link := filepath.Join(u.plugins, "torrents")
	os.Symlink(real, link)

	if err := u.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if content(t, u.exe) != "neuf" || content(t, real) != "plugin neuf" || content(t, filepath.Join(u.plugins, "perso")) != perso {
		t.Fatal(out)
	}
	if content(t, local) == "plugin neuf" {
		t.Fatal("plugin local remplacé")
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("lien remplacé")
	}
	if fi, _ := os.Stat(u.exe); fi.Mode().Perm() != 0o755 {
		t.Fatal(fi.Mode())
	}
	if l, _ := filepath.Glob(filepath.Join(filepath.Dir(u.exe), ".filou-*")); len(l) > 0 {
		t.Fatal(l)
	}
}

func TestUpdateRefuse(t *testing.T) {
	arch := "-" + runtime.GOOS + "-" + runtime.GOARCH
	for _, c := range []struct {
		name, current, file, body, want string
		fail                            bool
	}{
		{"plus récent", "0.11.0", "filou" + arch, "neuf", "plus récent", false},
		{"identique", "0.10.0", "filou" + arch, "ancien", "à jour", false},
		{"abîmé", "0.9.0", "filou" + arch, "abîméneuf", "abîmé", true},
		{"autre machine", "0.9.0", "filou-autre-riscv", "neuf", "pas de version publiée", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, out := newUpdater(t, updateServer(t, "0.10.0", map[string]string{c.file: c.body}), c.current)
			err := u.run(t.Context())
			if (err != nil) != c.fail || !strings.Contains(out.String()+fmt.Sprint(err), c.want) {
				t.Fatal(err, out)
			}
			if content(t, u.exe) != "ancien" {
				t.Fatal("filou a été remplacé")
			}
			if l, _ := os.ReadDir(filepath.Dir(u.exe)); len(l) != 2 {
				t.Fatal(l)
			}
		})
	}
}
