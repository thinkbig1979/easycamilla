package system

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// Events signals changes of outputs, such as a press of a volume key. The
// channel is closed when the audio system goes away. Without events, the
// check of every second still notices.
func Events() (<-chan struct{}, func()) {
	events := make(chan struct{}, 1)
	cmd := exec.Command("pactl", "subscribe")
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=")
	// The caller keeps its thread, see Session.run.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		close(events)
		return events, func() {}
	}
	go func() {
		for lines := bufio.NewScanner(out); lines.Scan(); {
			if strings.Contains(lines.Text(), "on sink #") {
				select {
				case events <- struct{}{}:
				default: // one is waiting already
				}
			}
		}
		_ = cmd.Wait()
		close(events)
	}()
	return events, func() { _ = cmd.Process.Kill() }
}
