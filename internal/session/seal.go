package session

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"easycamilla/internal/engine"
)

// CamillaDSP accepts commands from every program on this computer, without a
// password: another configuration, and with that a louder sound, or a file
// written as the user. It has no option against this. So once we are connected,
// we close its door from the outside: seal borrows the listening socket of our
// own child, and ties it to a network device that does not exist. Connections
// that are there already stay.
//
// To leave this out: remove this file and its test, call startEngineOnce
// instead of startEngine, and remove the call of close and Status.Open.

var errIntruder = errors.New("another program connected to CamillaDSP")

const noDevice = math.MaxInt32

// seal closes the port of a child process for new connections. ours is the
// port of our own side of the connection. Any other connection on the port
// until now is errIntruder. Other errors mean that this system does not allow it.
func seal(pid, port, ours int) error {
	// First, so that the files below are of this process.
	process, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return fmt.Errorf("pidfd_open: %w", err)
	}
	defer unix.Close(process)
	rows, err := connections(port)
	if err != nil {
		return err
	}
	inode := ""
	for _, r := range rows {
		if r.state == listening && r.local == address(port) {
			inode = r.inode
		}
	}
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	fd := -1
	for _, f := range files {
		if to, err := os.Readlink(dir + "/" + f.Name()); err == nil && to == "socket:["+inode+"]" {
			fd, _ = strconv.Atoi(f.Name())
		}
	}
	if fd < 0 {
		return errors.New("the port of CamillaDSP was not found")
	}
	socket, err := unix.PidfdGetfd(process, fd, 0)
	if err != nil {
		return fmt.Errorf("pidfd_getfd: %w", err)
	}
	defer unix.Close(socket)
	if err := unix.SetsockoptInt(socket, unix.SOL_SOCKET, unix.SO_BINDTOIFINDEX, noDevice); err != nil {
		return fmt.Errorf("SO_BINDTOIFINDEX: %w", err)
	}
	// Who came before the door was closed? A connection that was ended normally
	// stays in the table for a minute, so it counts too. One that was reset does
	// not: that leaves no trace. What it changed in the sound is repaired, because
	// the configuration is checked, but a file it wrote stays.
	if rows, err = connections(port); err != nil {
		return err
	}
	for _, r := range rows {
		if r.state != listening && r.local != address(ours) && r.remote != address(ours) {
			return errIntruder
		}
	}
	return nil
}

const listening = "0A"

type connection struct {
	local, remote string // as in the table, see address
	state, inode  string
}

// address is 127.0.0.1 with a port, as the kernel writes it in its table.
func address(port int) string {
	return fmt.Sprintf("%08X:%04X", binary.NativeEndian.Uint32([]byte{127, 0, 0, 1}), port)
}

// connections lists the TCP sockets of this computer with a port of 127.0.0.1
// on either side.
func connections(port int) (list []connection, err error) {
	b, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(b)) {
		w := strings.Fields(line)
		if len(w) < 10 {
			continue
		}
		if c := (connection{w[1], w[2], w[3], w[9]}); c.local == address(port) || c.remote == address(port) {
			list = append(list, c)
		}
	}
	return list, nil
}

const sealTries = 3

// startEngine starts the engine. If another program connected to it before we
// closed it, it starts again.
func (s *Session) startEngine() error {
	for range sealTries {
		if err := s.startEngineOnce(); !errors.Is(err, errIntruder) {
			return err
		}
	}
	s.stopEngine()
	return fmt.Errorf("%w each time, before it could be closed to others", errIntruder)
}

// close seals the engine, as soon as we are connected. If that is impossible
// here, the filters run anyway, and the status says so.
func (s *Session) close() error {
	err := seal(s.proc.cmd.Process.Pid, s.proc.port, s.client.LocalPort)
	if errors.Is(err, errIntruder) {
		return err
	}
	s.update(func(t *Status) {
		if t.Open = ""; err != nil {
			t.Open = err.Error()
		}
	})
	return nil
}

// CheckSeal tries with an engine that waits and opens no sound device whether
// it can be closed to other programs here.
func CheckSeal(bin string) error {
	runtime.LockOSThread() // see process
	defer runtime.UnlockOSThread()
	p, err := startProcess(bin, "--wait")
	if err != nil {
		return err
	}
	defer p.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := engine.Dial(ctx, p.port)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := seal(p.cmd.Process.Pid, p.port, c.LocalPort); !errors.Is(err, errIntruder) {
		return err
	}
	return nil
}
