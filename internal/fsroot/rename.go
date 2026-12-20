package fsroot

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameat2Fn allows tests to simulate filesystems (like FUSE/bindfs) that
// reject renameat2(RENAME_NOREPLACE) with EINVAL/ENOSYS/EOPNOTSUPP.
var renameat2Fn = unix.Renameat2

// RenameNoReplace renames srcName in srcDirFD to dstName in dstDirFD without
// overwriting an existing destination.
//
// Filesystems such as FUSE/bindfs and older NFS servers reject
// renameat2(RENAME_NOREPLACE) with EINVAL, ENOSYS, or EOPNOTSUPP. On those
// errors we verify non-existence via fstatat(AT_SYMLINK_NOFOLLOW) on the pinned
// destination directory FD and fall back to renameat.
func RenameNoReplace(srcDirFD int, srcName string, dstDirFD int, dstName string) error {
	err := renameat2Fn(srcDirFD, srcName, dstDirFD, dstName, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		var st unix.Stat_t
		statErr := unix.Fstatat(dstDirFD, dstName, &st, unix.AT_SYMLINK_NOFOLLOW)
		if statErr == nil {
			return unix.EEXIST
		}
		if !errors.Is(statErr, unix.ENOENT) {
			return statErr
		}
		return unix.Renameat(srcDirFD, srcName, dstDirFD, dstName)
	}
	return err
}

// SameDevice reports whether two directory roots live on the same filesystem
// device (st_dev). Returns false if either cannot be stat'd.
func SameDevice(a, b *os.Root) bool {
	if a == nil || b == nil {
		return false
	}
	fa, err := a.Open(".")
	if err != nil {
		return false
	}
	defer fa.Close()
	fb, err := b.Open(".")
	if err != nil {
		return false
	}
	defer fb.Close()
	var sa, sb unix.Stat_t
	if unix.Fstat(int(fa.Fd()), &sa) != nil || unix.Fstat(int(fb.Fd()), &sb) != nil {
		return false
	}
	return sa.Dev == sb.Dev
}
