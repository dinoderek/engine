package controlcmd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const recordUsage = "       engine initiative file put <initiative> <name> [<path|->] [--about <line>] [--version <n>]   (stdin by default)\n" +
	"         (--about says what it holds and when to read it, for the index; a later version keeps the line. --version is the one it was read at, to save over it)\n" +
	"       engine initiative file get <initiative> <name> [--version <n>] [--out <path>]\n" +
	"       engine initiative file list <initiative> [--json]\n" +
	"       engine initiative file rm|restore <initiative> <name>\n" +
	supersedeUsage +
	"       engine initiative measure add <initiative> <name> <value> <unit> [--commit <sha>] [--host <host>] [--conditions <text>] [--command <text>] [--file <name> [--version <n>]]\n" +
	"       engine initiative measure target <initiative> <name> <value> <unit>\n" +
	"       engine initiative measure list <initiative> [<name>] [--json]\n"

type recordCommand struct {
	req    control.Request
	path   string
	asJSON bool
}

// recordsOf is the command that a file or a measurement is given to, as its
// errors name it, and what it keeps them for.
type recordsOf struct{ command, owner, usage string }

func recordMain(of recordsOf, args []string, e Env) int {
	c, err := parseRecord(of, args)
	if err != nil {
		fmt.Fprintf(e.Err, "%s: %v\n%s", of.command, err, of.usage)
		return 2
	}
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintln(e.Err, of.command+":", err)
		return 2
	}
	client, err := makeClient(e)
	if err == nil {
		reader := archiveReader{ctx: cmp.Or(e.Context, context.Background()), call: call, client: client, e: e}
		err = c.run(reader)
	}
	if err != nil {
		fmt.Fprintln(e.Err, of.command+":", err)
		return 1
	}
	return 0
}

func parseRecord(of recordsOf, args []string) (recordCommand, error) {
	var c recordCommand
	if len(args) < 2 {
		return c, fmt.Errorf("an operation is required")
	}
	flags, pos := splitFlags(args[2:])
	if len(pos) == 0 {
		return c, fmt.Errorf("%s is required", of.owner)
	}
	c.req.ID = pos[0]
	fs := flag.NewFlagSet("initiative", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var err error
	if args[0] == "file" {
		err = c.parseFile(fs, args[1], pos[1:])
	} else {
		err = c.parseMeasure(fs, args[1], pos[1:])
	}
	if err != nil {
		return c, err
	}
	switch c.req.Op {
	case control.OpFileList, control.OpFileSuperseded, control.OpMeasureList:
		fs.BoolVar(&c.asJSON, "json", false, "")
	case control.OpFileGet:
		fs.StringVar(&c.path, "out", "", "")
	default:
		fs.StringVar(&c.req.Key, "request-key", "", "")
	}
	if err = fs.Parse(flags); err != nil {
		return c, err
	}
	if err = c.curated(); err != nil {
		return c, err
	}
	if c.req.Measure != nil && c.req.Measure.FileVersion > 0 && c.req.Measure.File == "" {
		return c, fmt.Errorf("--version requires --file")
	}
	return c, nil
}

func (c *recordCommand) parseFile(fs *flag.FlagSet, verb string, pos []string) error {
	if (verb == "list" || verb == "superseded") && len(pos) == 0 {
		c.req.Op = map[string]string{"list": control.OpFileList, "superseded": control.OpFileSuperseded}[verb]
		return nil
	}
	if len(pos) != 1 && (verb != "put" || len(pos) != 2) {
		return fmt.Errorf("a file name is required")
	}
	c.req.File = &control.InitiativeFileRequest{Name: pos[0]}
	switch verb {
	case "put":
		c.req.Op = control.OpFilePut
		c.path = "-"
		if len(pos) == 2 {
			c.path = pos[1]
		}
		fs.StringVar(&c.req.File.About, "about", "", "")
		fs.Func("version", "", fromOne("version", &c.req.Version))
	case "get":
		c.req.Op = control.OpFileGet
		fs.Func("version", "", fromOne("version", &c.req.Version))
	case "rm":
		c.req.Op = control.OpFileRemove
	case "restore":
		c.req.Op = control.OpFileRestore
	case "supersede", "unsupersede":
		c.parseCuration(fs, verb)
	default:
		return fmt.Errorf("unknown file operation %q", verb)
	}
	return nil
}

func (c *recordCommand) parseMeasure(fs *flag.FlagSet, verb string, pos []string) error {
	if verb == "list" && len(pos) <= 1 {
		c.req.Op = control.OpMeasureList
		if len(pos) == 1 {
			c.req.Body = pos[0]
		}
		return nil
	}
	if len(pos) != 3 || (verb != "add" && verb != "target") {
		return fmt.Errorf("add and target require a name, value and unit")
	}
	m := &control.Measurement{Name: pos[0], Value: pos[1], Unit: pos[2]}
	c.req.Measure = m
	if verb == "target" {
		c.req.Op = control.OpMeasureTarget
		return nil
	}
	c.req.Op = control.OpMeasureAdd
	fs.StringVar(&m.Commit, "commit", "", "")
	fs.StringVar(&m.Host, "host", "", "")
	fs.StringVar(&m.Conditions, "conditions", "", "")
	fs.StringVar(&m.Command, "command", "", "")
	fs.StringVar(&m.File, "file", "", "")
	fs.Func("version", "", fromOne("version", &m.FileVersion))
	return nil
}

func (c recordCommand) run(a archiveReader) error {
	switch c.req.Op {
	case control.OpFileGet:
		return c.get(a)
	case control.OpFilePut:
		if err := c.upload(a); err != nil {
			return c.changedSince(a, err)
		}
		return nil
	}
	out, err := a.call(a.ctx, a.client, c.req)
	if err != nil {
		return err
	}
	if c.asJSON || !slices.Contains([]string{control.OpFileList, control.OpFileSuperseded, control.OpMeasureList}, c.req.Op) {
		return writeJSON(a.e.Out, out)
	}
	var b strings.Builder
	if c.req.Op == control.OpFileSuperseded {
		b.WriteString(marksText(out.Supersessions))
	}
	for _, f := range out.Files {
		fmt.Fprintf(&b, "%s  v%d  %d bytes  %s  %s  %s", f.Name, f.Version, f.Size, f.Hash, summaryText(f.By), f.At.Format(time.RFC3339Nano))
		if f.Superseded != nil {
			b.WriteString("  " + supersededText(f.Superseded))
		}
		b.WriteByte('\n')
	}
	for _, m := range out.Measurements {
		fmt.Fprintf(&b, "%s  %s %s  %s  %s", m.Name, m.Value, m.Unit, m.At.Format(time.RFC3339Nano), summaryText(m.By))
		if m.Sequence == 0 {
			b.WriteString("  target")
		} else {
			fmt.Fprintf(&b, "  %s  %s  %s  %s", summaryText(m.Commit), summaryText(m.Host), summaryText(m.Conditions), summaryText(m.Command))
			if m.File != "" {
				fmt.Fprintf(&b, "  %s v%d", m.File, m.FileVersion)
			}
		}
		b.WriteByte('\n')
	}
	_, err = io.WriteString(a.e.Out, b.String())
	return err
}

func (c recordCommand) upload(a archiveReader) error {
	in := a.e.In
	if c.path != "-" {
		file, err := os.Open(c.path)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		in = file
	}
	data, err := io.ReadAll(io.LimitReader(in, control.InitiativeFileLimit+1))
	if err != nil {
		return err
	}
	if len(data) > control.InitiativeFileLimit {
		return fmt.Errorf("over the 32 MiB file limit")
	}
	r := c.req
	key := cmp.Or(r.Key, control.Secret())
	r.File.Upload = key
	r.File.Size = int64(len(data))
	r.File.Hash = fmt.Sprintf("%x", sha256.Sum256(data))
	for {
		end := min(len(data), r.After+control.ArchiveChunkSize)
		r.File.Data = data[r.After:end]
		r.Key = key
		if end < len(data) {
			r.Key = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d", key, r.After))))
		}
		out, err := a.call(a.ctx, a.client, r)
		if err != nil {
			return err
		}
		if end == len(data) {
			return writeJSON(a.e.Out, out)
		}
		r.After = end
	}
}

func printMeasures(b *strings.Builder, v control.InitiativeView) {
	fmt.Fprintf(b, "\nFiles  %s of 2 GiB\n", control.MemorySize(v.FileBytes))
	if len(v.Measures) == 0 {
		return
	}
	b.WriteString("\nMeasures\n")
	for _, m := range v.Measures {
		fmt.Fprintf(b, "   %s (%s)  start %s  now %s", m.Name, m.Unit, cmp.Or(m.Start, "—"), cmp.Or(m.Now, "—"))
		if !m.At.IsZero() {
			fmt.Fprintf(b, " (%s)", m.At.UTC().Format(time.RFC3339Nano))
		}
		fmt.Fprintf(b, "  target %s\n", cmp.Or(m.Target, "—"))
	}
}
