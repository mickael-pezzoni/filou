package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestConf(t *testing.T) {
	c, err := parseConf("# x\nurl = http://nas:9091/\nuser=bob\npassword = a=b#c\nvolume = /srv/dl:/downloads:rw\nvolume = /ssd:/downloads/tmp\n")
	if err != nil || c.URL != "http://nas:9091/transmission/rpc" || c.Password != "a=b#c" {
		t.Fatal(c, err)
	}
	for in, want := range map[string]string{"/downloads/a": "/srv/dl/a", "/downloads/tmp/a": "/ssd/a", "/downloads2": "/downloads2", "/downloads/": "/srv/dl"} {
		if got := c.host(in); got != want {
			t.Errorf("%s → %s, attendu %s", in, got, want)
		}
	}
	for _, bad := range []string{"volume = dl:/x", "volume = /x", "rien", "truc = 1", "url = nas"} {
		if _, err := parseConf(bad); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
}

func TestMarks(t *testing.T) {
	d := t.TempDir()
	for _, p := range []string{"tmp/Série/extras", "vieux/dedans", "films/vf", "ailleurs/x", "Nom_corrigé"} {
		os.MkdirAll(filepath.Join(d, p), 0o755)
	}
	for _, p := range []string{"film.mkv", "seul.mkv", ".cache", "tmp/reste.mkv", "tmp/Série/e1.mkv", "tmp/Série/ajout.srt", "ailleurs/f"} {
		os.WriteFile(filepath.Join(d, p), nil, 0o644)
	}
	const light = `{"torrents":[
	 {"id":1,"name":"film.mkv","downloadDir":"/downloads","status":6,"leftUntilDone":0,"sizeWhenDone":10,"metadataPercentComplete":1},
	 {"id":2,"name":"Série","downloadDir":"/downloads","status":4,"leftUntilDone":1,"sizeWhenDone":1000,"metadataPercentComplete":1},
	 {"id":3,"name":"pause","downloadDir":"/downloads","status":0,"leftUntilDone":5,"sizeWhenDone":10,"metadataPercentComplete":1},
	 {"id":4,"name":"magnet","downloadDir":"/downloads","status":4,"leftUntilDone":0,"sizeWhenDone":0,"metadataPercentComplete":0.5},
	 {"id":6,"name":"Nom/corrigé","downloadDir":"/downloads","status":6,"metadataPercentComplete":1},
	 {"id":7,"name":"vf.mkv","downloadDir":"/downloads/films/vf","status":6,"metadataPercentComplete":1},
	 {"id":5,"name":"ailleurs","downloadDir":"/autre","status":6,"metadataPercentComplete":1}]}`
	const full = `{"torrents":[{"id":2,"name":"Série","status":4,"leftUntilDone":1,"metadataPercentComplete":1,
	 "files":[{"name":"Série/e1.mkv","length":500,"bytesCompleted":500},{"name":"Série/e2.mkv","length":500,"bytesCompleted":499},{"name":"Série/extras/b.mkv","length":9,"bytesCompleted":0}],
	 "fileStats":[{"wanted":true},{"wanted":true},{"wanted":false}]}]}`
	const lost = `{"torrents":[{"id":6,"files":[{"name":"Nom_corrigé/a.mkv"}]}]}`
	empty := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, _ := r.BasicAuth(); p != "secret" {
			w.WriteHeader(401)
			return
		}
		if r.Header.Get("X-Transmission-Session-Id") != "jeton" {
			w.Header().Set("X-Transmission-Session-Id", "jeton")
			w.WriteHeader(409)
			return
		}
		var q struct {
			Method    string
			Arguments struct{ IDs []int }
		}
		json.NewDecoder(r.Body).Decode(&q)
		a := light
		if q.Method == "session-get" {
			a = `{"download-dir":"/downloads","incomplete-dir":"/downloads/tmp","incomplete-dir-enabled":true}`
		} else if empty {
			a = `{"torrents":[]}`
		} else if len(q.Arguments.IDs) == 1 && q.Arguments.IDs[0] == 2 {
			a = full
		} else if q.Arguments.IDs != nil {
			a = lost
		}
		w.Write([]byte(`{"result":"success","arguments":` + a + `}`))
	}))
	defer srv.Close()
	conf := Config{URL: srv.URL, User: "bob", Password: "secret", Volumes: []Volume{{d, "/downloads"}}}

	see := func(dir string) map[string]string {
		t.Helper()
		l, err := (&Client{conf: conf}).marks(dir)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, k := range l {
			out[k.Name] = k.Badge + "/" + k.Color
		}
		return out
	}
	check := func(got map[string]string, want map[string]string) {
		t.Helper()
		for n, w := range want {
			if got[n] != w {
				t.Errorf("%s : %q, attendu %q", n, got[n], w)
			}
		}
	}
	check(see(d), map[string]string{"film.mkv": "complet/green", "pause": "50 %/red", "magnet": "attente/yellow", "ailleurs": ""})
	tmp := filepath.Join(d, "tmp")
	check(see(tmp), map[string]string{"Série": "99 %/yellow", "film.mkv": ""})
	check(see(filepath.Join(tmp, "Série")), map[string]string{"e1.mkv": "complet/green", "e2.mkv.part": "99 %/yellow", "extras": "exclu/gray"})
	link := filepath.Join(t.TempDir(), "lien")
	os.Symlink(d, link)
	check(see(link), map[string]string{"film.mkv": "complet/green"})

	const o = "orphelin/gray"
	// Signalés : ce qu'aucun torrent n'utilise. Épargnés : dossiers menant à un
	// téléchargement, fichiers cachés, homonymes et noms corrigés sur le disque.
	check(see(d), map[string]string{"seul.mkv": o, "vieux": o, "films": "", "tmp": "", ".cache": "", "ailleurs": "", "Nom_corrigé": ""})
	check(see(filepath.Join(d, "vieux")), map[string]string{"dedans": o})
	check(see(filepath.Join(d, "ailleurs")), map[string]string{"x": "", "f": ""})
	check(see(tmp), map[string]string{"reste.mkv": o})
	check(see(filepath.Join(tmp, "Série")), map[string]string{"ajout.srt": o, "e1.mkv": "complet/green"})
	check(see(filepath.Dir(d)), map[string]string{filepath.Base(d): ""}) // hors des téléchargements
	l, _ := (&Client{conf: conf}).marks(d)
	if r := pickOrphans(l); len(r.Select) != 2 || r.Select[0] != "seul.mkv" || r.Select[1] != "vieux" {
		t.Fatal(r)
	}
	empty = true
	check(see(d), map[string]string{"seul.mkv": ""})

	conf.Password = "faux"
	if _, err := (&Client{conf: conf}).marks(d); err == nil || err.Error() != "utilisateur ou mot de passe refusé" {
		t.Fatal(err)
	}
}
