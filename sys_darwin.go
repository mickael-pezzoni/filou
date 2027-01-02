package main

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Équivalents macOS de sys_linux.go.

const (
	openCmd   = "open"
	sha256Cmd = "shasum -a 256" // sha256sum manque sur les versions anciennes
)

// configDir : ~/.config comme sous Linux, et non ~/Library/Application Support.
func configDir() (string, error) {
	if c := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(c) {
		return c, nil
	}
	h, err := os.UserHomeDir()
	return filepath.Join(h, ".config"), err
}

func selfExe() (string, error) { return os.Executable() }

func renameExcl(from, to string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_EXCL)
}

func otherMount(src, dir string) bool { return false }

func fsInfo(p string) (k fsKind) {
	var st unix.Statfs_t
	if unix.Statfs(p, &st) != nil {
		return
	}
	switch unix.ByteSliceToString(st.Fstypename[:]) {
	case "apfs", "hfs":
		k.inodes = true
	}
	return
}

// offloaded dit si le contenu n'est que dans iCloud : le lire le téléchargerait.
func offloaded(s *syscall.Stat_t) bool {
	const dataless = 0x40000000 // SF_DATALESS
	return s.Flags&dataless != 0
}
