package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// Tout ce qui dépend du système est ici, et dans sys_darwin.go pour macOS.

const (
	openCmd   = "xdg-open"
	sha256Cmd = "sha256sum"
)

func configDir() (string, error) { return os.UserConfigDir() }

// selfExe reste valable si filou est mis à jour entre-temps.
func selfExe() (string, error) { return "/proc/self/exe", nil }

func renameExcl(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}

// otherMount dit si src et dir, sur un même disque, sont vus à travers deux
// montages différents.
func otherMount(src, dir string) bool {
	var x, y unix.Statx_t
	e1 := unix.Statx(unix.AT_FDCWD, src, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &x)
	e2 := unix.Statx(unix.AT_FDCWD, dir, 0, unix.STATX_MNT_ID, &y)
	return e1 == nil && e2 == nil && x.Mask&y.Mask&unix.STATX_MNT_ID != 0 && x.Mnt_id != y.Mnt_id
}

func fsInfo(p string) (k fsKind) {
	var st unix.Statfs_t
	if unix.Statfs(p, &st) != nil {
		return
	}
	switch int64(st.Type) {
	case unix.PROC_SUPER_MAGIC, unix.SYSFS_MAGIC:
		k.fake = true
	case unix.FUSE_SUPER_MAGIC:
		k.pool = true
	case unix.EXT4_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.TMPFS_MAGIC,
		unix.F2FS_SUPER_MAGIC, 0x2fc12fc1: // ZFS
		k.inodes = true
	}
	return
}

func offloaded(*syscall.Stat_t) bool { return false }
