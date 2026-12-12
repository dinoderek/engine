package hostops

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// paneTailBytes bounds how much of a pane log is read to find its last lines.
const paneTailBytes = 8 << 10

// paneTail is the tail of the pane log in run directory dir, as of the
// host's clock.
func (d Deps) paneTail(dir string) string {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	return paneTailOf(filepath.Join(dir, session.PaneLog), now(), PaneTailAge)
}

// logWrite is when the pane log in run directory dir was last written, and
// whether that was within PaneTailAge of now: the run ended recently, or
// still runs.
func logWrite(now time.Time, dir string) (time.Time, bool) {
	info, err := os.Stat(filepath.Join(dir, session.PaneLog))
	if err != nil || now.Sub(info.ModTime()) > PaneTailAge {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// paneTailOf is the last PaneTailLines lines of the pane log at path, or empty
// when it is missing, unreadable or was last written before now less age. The
// log holds the window's raw output, so a partial first line is dropped.
func paneTailOf(path string, now time.Time, age time.Duration) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || now.Sub(info.ModTime()) > age {
		return ""
	}
	cut := info.Size() > paneTailBytes
	if cut {
		if _, err := f.Seek(-paneTailBytes, io.SeekEnd); err != nil {
			return ""
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(stripControl(string(data)), "\r\n"), "\n")
	if cut && len(lines) > 1 {
		lines = lines[1:]
	}
	return strings.Join(lines[max(len(lines)-PaneTailLines, 0):], "\n")
}

// controlSeq matches the terminal control sequences a TUI writes to its pane:
// CSI and OSC sequences, and any other escape.
var controlSeq = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b.?`)

// stripControl is s without its control sequences, and without the control
// characters other than newline and tab, which a notice cannot show.
func stripControl(s string) string {
	s = controlSeq.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
