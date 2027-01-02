package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Policy dit quoi faire quand la destination existe déjà.
// Les dossiers portant le même nom sont fusionnés (sauf avec KeepBoth) et la
// règle s'applique alors à chaque fichier.
type Policy int

const (
	Skip Policy = iota
	Overwrite
	KeepBoth
)

const chunk = 8 << 20

// Op porte l'état d'une opération : annulation, règle de conflit et compteurs.
type Op struct {
	ctx     context.Context
	policy  Policy
	onBytes func(int64) // octets copiés
	onTotal func(int64) // octets ajoutés au total prévu
	onFile  func(string)
	onPart  func(string) // copie partielle en cours, "" ensuite
	onSkip  func(string)
	onError func(string, error)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func devOf(p string) (uint64, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, err
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Dev), nil
}

func ldevOf(p string) (uint64, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Dev), nil
}

func freeSpace(p string) (free, total uint64, err error) {
	var s unix.Statfs_t
	if err = unix.Statfs(p, &s); err != nil {
		return
	}
	return s.Bavail * uint64(s.Bsize), s.Blocks * uint64(s.Bsize), nil
}

// renameNoReplace renomme sans jamais écraser une cible existante.
func renameNoReplace(from, to string) error {
	err := renameExcl(from, to)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOTSUP) {
		// Certains systèmes de fichiers (NFS, FUSE...) n'ont pas NOREPLACE.
		if exists(to) && !sameEntry(from, to) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: unix.EEXIST}
		}
		return os.Rename(from, to)
	}
	if errors.Is(err, unix.EEXIST) && sameEntry(from, to) {
		return os.Rename(from, to)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// sameEntry dit si from et to désignent un seul élément dont seule la casse
// change : « Film » et « film », sur un disque qui ne les distingue pas.
func sameEntry(from, to string) bool {
	if from == to || filepath.Dir(from) != filepath.Dir(to) {
		return false
	}
	a, e1 := os.Lstat(from)
	b, e2 := os.Lstat(to)
	if e1 != nil || e2 != nil || !os.SameFile(a, b) {
		return false
	}
	// Deux liens physiques sont deux éléments distincts d'un même fichier.
	st, ok := a.Sys().(*syscall.Stat_t)
	return a.IsDir() || ok && st.Nlink == 1
}

// freeName trouve « nom (2).ext », « nom (3).ext »...
func freeName(p string, isDir bool) string {
	if !exists(p) {
		return p
	}
	dir, stem, ext := filepath.Dir(p), filepath.Base(p), ""
	if !isDir {
		stem, ext = splitExt(stem)
	}
	for i := 2; ; i++ {
		c := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if !exists(c) {
			return c
		}
	}
}

func splitExt(name string) (stem, ext string) {
	ext = filepath.Ext(name)
	if ext == name { // .bashrc
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}

// treeSize additionne la taille des fichiers sous p, sans suivre les liens.
func treeSize(ctx context.Context, p string) (size int64, files int) {
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			files++
			if fi, e := d.Info(); e == nil && fi.Mode().IsRegular() {
				size += fi.Size()
			}
		}
		return nil
	})
	return
}

// checkInside refuse de copier ou déplacer un dossier dans lui-même.
func checkInside(src, destDir string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return nil
	}
	s, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	d, err := filepath.EvalSymlinks(destDir)
	if err != nil {
		return err
	}
	errIn := errors.New("impossible de mettre un dossier dans lui-même")
	if d == s || strings.HasPrefix(d, strings.TrimSuffix(s, "/")+"/") {
		return errIn
	}
	// Le même dossier peut s'écrire autrement : /Films et /films sous macOS.
	for ; ; d = filepath.Dir(d) {
		if dfi, err := os.Stat(d); err == nil && os.SameFile(fi, dfi) {
			return errIn
		}
		if d == filepath.Dir(d) {
			return nil
		}
	}
}

var errSame = errors.New("la source et la destination sont le même fichier")
var errType = errors.New("un élément de type différent porte déjà ce nom")

// Transfer copie ou déplace src dans destDir. Renvoie le chemin créé si
// l'élément entier a été déplacé vers un nom libre (annulable), sinon "".
func (o *Op) Transfer(src, destDir string, move, counted bool) string {
	if err := checkInside(src, destDir); err != nil {
		o.onError(src, err)
		return ""
	}
	fi, err := os.Lstat(src)
	if err != nil {
		o.onError(src, err)
		return ""
	}
	dst := filepath.Join(destDir, filepath.Base(src))
	if o.policy == KeepBoth {
		dst = freeName(dst, fi.IsDir())
	}
	fresh := !exists(dst)
	ok := false
	if move {
		ok = o.move(src, dst, counted)
	} else {
		ok = o.copy(src, dst, false)
	}
	if ok && fresh && move {
		return dst
	}
	return ""
}

func (o *Op) move(src, dst string, counted bool) bool {
	if o.ctx.Err() != nil {
		return false
	}
	sfi, err := os.Lstat(src)
	if err != nil {
		o.onError(src, err)
		return false
	}
	o.onFile(src)
	if dfi, err := os.Lstat(dst); err == nil {
		if os.SameFile(sfi, dfi) {
			o.onError(src, errSame)
			return false
		}
		if sfi.IsDir() && dfi.IsDir() {
			ents, err := os.ReadDir(src)
			if err != nil {
				o.onError(src, err)
				return false
			}
			ok := true
			for _, e := range ents {
				ok = o.move(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), counted) && ok
			}
			if ok {
				if err := os.Remove(src); err != nil {
					o.onError(src, err)
					return false
				}
			}
			return ok
		}
		if sfi.IsDir() || dfi.IsDir() {
			o.onError(src, errType)
			return false
		}
		if o.policy != Overwrite {
			o.onSkip(src)
			return false
		}
		err = os.Rename(src, dst)
		if err == nil {
			return true
		}
		if !errors.Is(err, unix.EXDEV) {
			o.onError(src, err)
			return false
		}
	} else {
		err = renameNoReplace(src, dst)
		if err == nil {
			return true
		}
		if !errors.Is(err, unix.EXDEV) {
			o.onError(src, err)
			return false
		}
	}
	// Autre disque : copie complète, puis suppression de chaque source copiée.
	if !counted {
		n, _ := treeSize(o.ctx, src)
		o.onTotal(n)
	}
	return o.copy(src, dst, true)
}

// copy copie src vers dst ; avec remove, chaque source est supprimée une fois
// sa copie entièrement écrite sur le disque.
func (o *Op) copy(src, dst string, remove bool) bool {
	if o.ctx.Err() != nil {
		return false
	}
	fi, err := os.Lstat(src)
	if err != nil {
		o.onError(src, err)
		return false
	}
	o.onFile(src)
	dfi, derr := os.Lstat(dst)
	if derr == nil {
		if os.SameFile(fi, dfi) {
			o.onError(src, errSame)
			return false
		}
		if fi.IsDir() != dfi.IsDir() {
			o.onError(src, errType)
			return false
		}
		if !fi.IsDir() && o.policy != Overwrite {
			o.onSkip(src)
			return false
		}
	}

	if fi.IsDir() {
		ents, err := os.ReadDir(src)
		if err != nil {
			o.onError(src, err)
			return false
		}
		if derr != nil {
			if err := os.Mkdir(dst, 0o700); err != nil {
				o.onError(src, err)
				return false
			}
		}
		ok := true
		for _, e := range ents {
			ok = o.copy(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), remove) && ok
		}
		if derr != nil {
			copyMeta(dst, fi)
		}
		if ok && remove {
			if err := os.Remove(src); err != nil {
				o.onError(src, err)
				return false
			}
		}
		return ok
	}

	tmp := filepath.Join(filepath.Dir(dst), fmt.Sprintf(".filou-%08x.part", rand.Uint32()))
	o.onPart(tmp)
	defer o.onPart("")
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		var target string
		if target, err = os.Readlink(src); err == nil {
			err = os.Symlink(target, tmp)
		}
	case fi.Mode().IsRegular():
		err = o.copyData(src, tmp, fi)
	default:
		err = errors.New("fichier spécial non pris en charge")
	}
	if err == nil {
		if derr == nil {
			err = os.Rename(tmp, dst)
		} else {
			err = renameNoReplace(tmp, dst)
		}
		if err != nil {
			os.Remove(tmp)
		}
	}
	if err != nil {
		if o.ctx.Err() == nil {
			o.onError(src, err)
		}
		return false
	}
	if remove {
		if err := os.Remove(src); err != nil {
			o.onError(src, fmt.Errorf("copié, mais l'original n'a pas pu être supprimé : %w", err))
			return false
		}
	}
	return true
}

func (o *Op) copyData(src, tmp string, fi fs.FileInfo) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if e := out.Close(); err == nil {
			err = e
		}
		if err != nil {
			os.Remove(tmp)
		} else {
			copyMeta(tmp, fi)
		}
	}()
	sd, _ := devOf(src)
	dd, _ := devOf(tmp)
	if free, _, e := freeSpace(filepath.Dir(tmp)); e == nil && sd != dd && uint64(fi.Size()) > free {
		return fmt.Errorf("espace insuffisant : %s nécessaires, %s libres", human(fi.Size()), human(int64(free)))
	}
	var n int64
	for {
		if err := o.ctx.Err(); err != nil {
			return err
		}
		// io.CopyN utilise copy_file_range quand c'est possible.
		c, err := io.CopyN(out, in, chunk)
		n += c
		o.onBytes(c)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if now, e := in.Stat(); e != nil || now.Size() != n || !now.ModTime().Equal(fi.ModTime()) {
		return errors.New("le fichier a changé pendant la copie")
	}
	return out.Sync()
}

// copyMeta est « au mieux » : FAT, NTFS ou SMB refusent souvent les droits.
func copyMeta(dst string, fi fs.FileInfo) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		_ = os.Lchown(dst, int(st.Uid), int(st.Gid))
	}
	_ = os.Chmod(dst, fi.Mode())
	_ = os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}

// Delete supprime définitivement. Un point de montage est refusé.
func Delete(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		a, e1 := ldevOf(p)
		b, e2 := ldevOf(filepath.Dir(p))
		if e1 != nil || e2 != nil || a != b || filepath.Dir(p) == p {
			return errors.New("c'est un point de montage, suppression refusée")
		}
	}
	if err := os.RemoveAll(p); err != nil {
		return err
	}
	// Élément supprimé depuis une corbeille : retirer aussi sa fiche.
	if d := filepath.Dir(p); filepath.Base(d) == "files" {
		info := filepath.Join(filepath.Dir(d), "info", filepath.Base(p)+".trashinfo")
		if exists(info) {
			os.Remove(info)
		}
	}
	return nil
}

type Pair struct{ From, To string }

// RenameBatch renomme tout ou rien, y compris quand les noms s'échangent.
func RenameBatch(pairs []Pair) error {
	src := map[string]bool{}
	for _, p := range pairs {
		src[p.From] = true
	}
	for _, p := range pairs {
		if !src[p.To] && exists(p.To) && !sameEntry(p.From, p.To) {
			return fmt.Errorf("« %s » existe déjà", filepath.Base(p.To))
		}
	}
	var done []Pair
	step := func(from, to string) error {
		if err := renameNoReplace(from, to); err != nil {
			for i := len(done) - 1; i >= 0; i-- {
				if e := renameNoReplace(done[i].To, done[i].From); e != nil {
					err = fmt.Errorf("%w ; retour en arrière incomplet, voir %s", err, done[i].To)
				}
			}
			return err
		}
		done = append(done, Pair{from, to})
		return nil
	}
	cur := make([]string, len(pairs))
	for i, p := range pairs {
		cur[i] = p.From
		if src[p.To] && p.To != p.From {
			// La cible est elle-même renommée : tout le lot passe par des noms temporaires.
			for j, q := range pairs {
				t := filepath.Join(filepath.Dir(q.From), fmt.Sprintf(".filou-%08x-%d.tmp", rand.Uint32(), j))
				if err := step(q.From, t); err != nil {
					return err
				}
				cur[j] = t
			}
			break
		}
	}
	for i, p := range pairs {
		if cur[i] == p.To {
			continue
		}
		if err := step(cur[i], p.To); err != nil {
			return err
		}
	}
	return nil
}
