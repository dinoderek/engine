package hostops

import (
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestMain unsets TMUX once, before any test runs: a shell inside tmux
// would otherwise point every test's tmux at the operator's server. Doing
// it here rather than in each test lets the tmux tests run in parallel.
func TestMain(m *testing.M) {
	if err := os.Unsetenv("TMUX"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// started and sockets name the private tmux sockets: tests that start in
// the same instant never share a server, and a server a killed earlier test
// binary left behind is never reused by one that gets the same pid.
var (
	started = time.Now().UnixNano()
	sockets atomic.Int64
)

// writeExec writes a file a test will run, holding off every fork in the
// process until the file is closed: a child forked while it is open for
// writing would keep it open until that child execs, and running the file
// meanwhile fails with "text file busy".
func writeExec(path string, data []byte, mode os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, data, mode)
}
