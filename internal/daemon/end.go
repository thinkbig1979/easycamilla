package daemon

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// End asks the background process to stop, as at logout: the output is muted,
// because the filters go away. It works for every version, because it uses a
// signal and not a request. The process is the one that listens on our socket.
func End(dirs Dirs) error {
	c, err := net.DialTimeout("unix", dirs.Socket(), time.Second)
	if err != nil {
		return nil // it does not run
	}
	defer c.Close()
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var failed error
	if err := raw.Control(func(fd uintptr) { peer, failed = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return err
	}
	if failed != nil {
		return failed
	}
	if int(peer.Uid) != os.Getuid() || peer.Pid <= 1 || int(peer.Pid) == os.Getpid() {
		return fmt.Errorf("the background process (%d) is not ours", peer.Pid)
	}
	process, err := unix.PidfdOpen(int(peer.Pid), 0)
	if errors.Is(err, unix.ESRCH) {
		return nil // just ended
	} else if err != nil {
		return fmt.Errorf("cannot end the background process: %w", err)
	}
	defer unix.Close(process)
	if err := unix.PidfdSendSignal(process, unix.SIGTERM, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("cannot end the background process: %w", err)
	}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(process), Events: unix.POLLIN}}, 1000)
		if n > 0 {
			return nil
		} else if err != nil && !errors.Is(err, unix.EINTR) {
			return err
		}
	}
	return errors.New("the background process does not stop")
}
