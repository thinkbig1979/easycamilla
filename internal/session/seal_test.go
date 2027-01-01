package session

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestMain plays the engine: a server that answers every connection.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_ENGINE") == "" {
		os.Exit(m.Run())
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	for {
		c, err := l.Accept()
		if err != nil {
			panic(err)
		}
		go func() { _, _ = io.Copy(c, c) }()
	}
}

func fakeEngine(t *testing.T) (pid, port int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "FAKE_ENGINE=1")
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if _, err := fmt.Fscan(out, &port); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid, port
}

func dial(t *testing.T, port int) (net.Conn, error) {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err == nil {
		t.Cleanup(func() { c.Close() })
	}
	return c, err
}

func echo(c net.Conn) error {
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 2)
	_, err := c.Write([]byte("ok"))
	if err == nil {
		_, err = io.ReadFull(c, b)
	}
	return err
}

func sealOrSkip(t *testing.T, pid, port int, ours net.Conn) error {
	t.Helper()
	err := seal(pid, port, ours.LocalAddr().(*net.TCPAddr).Port)
	if err != nil && !errors.Is(err, errIntruder) {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skip("this system does not allow it: ", err)
		}
		t.Fatal(err)
	}
	return err
}

func TestSealRefusesOtherPrograms(t *testing.T) {
	pid, port := fakeEngine(t)
	ours, err := dial(t, port)
	if err != nil {
		t.Fatal(err)
	}
	if err := sealOrSkip(t, pid, port, ours); err != nil {
		t.Fatal(err)
	}
	if _, err := dial(t, port); err == nil {
		t.Error("another program still gets in")
	}
	if err := echo(ours); err != nil {
		t.Errorf("our own connection is gone: %v", err)
	}
}

func TestSealNoticesWhoCameFirst(t *testing.T) {
	for _, left := range []bool{false, true} { // still there, or gone again
		pid, port := fakeEngine(t)
		other, err := dial(t, port)
		if err == nil {
			err = echo(other)
		}
		if err != nil {
			t.Fatal(err)
		}
		if left {
			other.Close()
		}
		ours, err := dial(t, port)
		if err != nil {
			t.Fatal(err)
		}
		if err := sealOrSkip(t, pid, port, ours); !errors.Is(err, errIntruder) {
			t.Errorf("left=%v: got %v", left, err)
		}
	}
}

// An unrelated connection with the same port number, on another address.
func TestSealIgnoresOtherAddresses(t *testing.T) {
	pid, port := fakeEngine(t)
	l, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.3"), Port: port}}
	c, err := d.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ours, err := dial(t, port)
	if err != nil {
		t.Fatal(err)
	}
	if err := sealOrSkip(t, pid, port, ours); err != nil {
		t.Errorf("false alarm: %v", err)
	}
}
