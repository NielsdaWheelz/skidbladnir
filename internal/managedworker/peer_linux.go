package managedworker

import "golang.org/x/sys/unix"

func peerPID(fd int) (int, error) {
	credential, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(credential.Pid), nil
}
