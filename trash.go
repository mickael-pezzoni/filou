package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Corbeille au format freedesktop.org : la même que celle du bureau.

func homeTrash() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(h, ".local", "share")
	}
	return filepath.Join(base, "Trash"), nil
}

// trashFor renvoie la corbeille du disque contenant dir, et la racine de ce
// disque ("" pour la corbeille personnelle).
func trashFor(dir string) (trash, top string, err error) {
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", err
	}
	dev, err := devOf(dir)
	if err != nil {
		return "", "", err
	}
	if ht, e := homeTrash(); e == nil {
		p := ht
		for !exists(p) && p != "/" {
			p = filepath.Dir(p)
		}
		if d, e := devOf(p); e == nil && d == dev {
			return ht, "", nil
		}
	}
	top = dir
	for top != "/" {
		d, e := devOf(filepath.Dir(top))
		if e != nil || d != dev {
			break
		}
		top = filepath.Dir(top)
	}
	uid := fmt.Sprint(os.Getuid())
	shared := filepath.Join(top, ".Trash")
	if fi, e := os.Lstat(shared); e == nil && fi.IsDir() && fi.Mode()&fs.ModeSticky != 0 {
		return filepath.Join(shared, uid), top, nil
	}
	return filepath.Join(top, ".Trash-"+uid), top, nil
}

func infoPath(trashed string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(trashed)), "info", filepath.Base(trashed)+".trashinfo")
}

// Trash met p à la corbeille et renvoie son nouvel emplacement.
func Trash(p string) (string, error) {
	if _, err := os.Lstat(p); err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return "", err
	}
	real := filepath.Join(dir, filepath.Base(p))
	trash, top, err := trashFor(dir)
	if err != nil {
		return "", err
	}
	if checkInside(real, trash) != nil && exists(trash) {
		return "", errors.New("cet élément contient la corbeille")
	}
	if rel, e := filepath.Rel(trash, real); e == nil && filepath.IsLocal(rel) {
		return "", errors.New("déjà dans la corbeille (D pour supprimer définitivement)")
	}
	files, infos := filepath.Join(trash, "files"), filepath.Join(trash, "info")
	for _, d := range []string{files, infos} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", fmt.Errorf("corbeille indisponible sur ce disque (D pour supprimer définitivement) : %w", err)
		}
	}
	rec := real
	if top != "" {
		rec, _ = filepath.Rel(top, real)
	}
	body := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n",
		(&url.URL{Path: rec}).EscapedPath(), time.Now().Format("2006-01-02T15:04:05"))
	stem, ext := splitExt(filepath.Base(p))
	for i := 1; ; i++ {
		name := stem + ext
		if i > 1 {
			name = fmt.Sprintf("%s.%d%s", stem, i, ext)
		}
		dst, info := filepath.Join(files, name), filepath.Join(infos, name+".trashinfo")
		f, err := os.OpenFile(info, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(body)
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil {
			err = renameNoReplace(real, dst)
		}
		if err == nil {
			return dst, nil
		}
		os.Remove(info)
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
}
