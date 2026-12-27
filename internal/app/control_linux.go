package app

import (
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

func controlPeer(c *net.UnixConn, want uint32) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var peer *syscall.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		peer, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return err == nil && credErr == nil && peer != nil && peer.Uid == want
}

func openControlSocket(path, peer string) (*privateListener, error) {
	account, err := user.Lookup(peer)
	if err != nil {
		return nil, errors.New("invalid administration peer account")
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil || uid == 0 {
		return nil, errors.New("administration requires an unprivileged peer")
	}
	parent := filepath.Dir(path)
	dir, err := os.Lstat(parent)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0027 != 0 || dir.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("administration directory must be private and owned by SkyFeed")
	}
	if st, statErr := os.Lstat(path); statErr == nil {
		if st.Mode()&os.ModeSocket == 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return nil, errors.New("administration path is occupied")
		}
		c, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond)
		if c != nil {
			_ = c.Close()
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, errors.New("administration socket already active")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		return nil, err
	}
	// The private setgid directory supplies the dedicated dashboard group.
	st, err := os.Lstat(path)
	if err != nil || st.Sys().(*syscall.Stat_t).Gid != dir.Sys().(*syscall.Stat_t).Gid {
		_ = l.Close()
		return nil, errors.New("administration socket did not inherit the private group")
	}
	if err = os.Chmod(path, 0660); err != nil {
		_ = l.Close()
		return nil, err
	}
	return &privateListener{UnixListener: l, uid: uint32(uid), slots: make(chan struct{}, 12)}, nil
}
