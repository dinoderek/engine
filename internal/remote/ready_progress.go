package remote

import (
	"bytes"
	"io"

	"github.com/dinoderek/engine/internal/hostops"
)

// readyProgress keeps SSH diagnostics in the exchange's stderr buffer and
// forwards only complete readiness timing lines to the operator.
type readyProgress struct {
	out        io.Writer
	host, repo string
	line       [512]byte
	used       int
	overflow   bool
}

func (p *readyProgress) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		part, rest, complete := bytes.Cut(data, []byte("\n"))
		if len(part) > len(p.line)-p.used {
			p.overflow = true
		}
		if !p.overflow {
			p.used += copy(p.line[p.used:], part)
		}
		if complete {
			p.flush()
		}
		data = rest
	}
	return n, nil
}

func (p *readyProgress) flush() {
	line := string(p.line[:p.used])
	if !p.overflow && hostops.ReadyTimingLine(line, p.host, p.repo) {
		_, _ = io.WriteString(p.out, line+"\n")
	}
	p.used, p.overflow = 0, false
}
