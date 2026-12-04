package server

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func unixPeerIsOwner(conn *net.UnixConn) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Xucred
	var credErr error
	controlErr := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	})
	// Darwin's XUCRED_VERSION is 0; unknown credential layouts fail closed.
	return controlErr == nil && credErr == nil && cred != nil && cred.Version == 0 && cred.Uid == uint32(os.Geteuid())
}
