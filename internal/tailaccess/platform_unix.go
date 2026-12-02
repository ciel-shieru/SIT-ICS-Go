//go:build !windows

package tailaccess

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"syscall"
)

func lockState(dir string) (*os.File, error) {
	f, e := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("tailcat state directory is already in use")
	}
	return f, nil
}
func unlockState(f *os.File) {
	if f != nil {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}
}
func protectDir(dir string, _ bool) error {
	st, e := os.Lstat(dir)
	if e != nil {
		return e
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0077 != 0 {
		return errors.New("tailcat state directory must be private (mode 0700)")
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return errors.New("tailcat state directory must be owned by the current user")
	}
	return nil
}
func checkPrivate(_ string, st os.FileInfo) error {
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return errors.New("tailcat state file must be private and regular")
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return errors.New("tailcat state file must be owned by the current user")
	}
	return nil
}
func replaceFile(from, to string) error { return os.Rename(from, to) }
func syncDir(dir string) error {
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
