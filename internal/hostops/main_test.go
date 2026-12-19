package hostops

import (
	"fmt"
	"os"
	"sync/atomic"
	"testing"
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

// sockets numbers the private tmux sockets, so tests that start in the
// same instant never share a server.
var sockets atomic.Int64
