package codex

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// failedCodexTurn is a stored turn that failed on the usage limit.
const failedCodexTurn = `{"data":[{"id":"turn-a","status":"failed","startedAt":900,"completedAt":1000,"error":{"codexErrorInfo":"usageLimitExceeded"}}]}`

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExec(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// writeExec writes a file a test will run, holding off every fork in the
// process until the file is closed: a child forked while it is open for
// writing would keep it open until that child execs, and running the file
// meanwhile fails with "text file busy".
func writeExec(path string, data []byte, mode os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, data, mode)
}
