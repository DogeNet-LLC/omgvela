package ipc

import "golang.org/x/sys/unix"

func peerID(fd int) (uint32, error) {
	u, e := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if e != nil {
		return 0, e
	}
	return u.Uid, nil
}
