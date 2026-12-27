package controlcmd

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// archiveUsage is `engine archive`'s usage text.
const archiveUsage = "usage: engine archive list <task-id|run-id> [--json]\n" +
	"       engine archive get <run-id> <file> [--out <path>]   (to standard output without --out)\n"

// archiveMain is `engine archive`: the operator's read of the run archive,
// a task's or a run's files, or one file as it was, through the server
// only.
func archiveMain(args []string, e Env) int {
	flags, pos := splitFlags(args)
	asJSON, out, err := archiveFlags(flags)
	if err != nil || len(pos) < 2 || pos[0] == "list" && len(pos) != 2 || pos[0] == "get" && len(pos) != 3 || pos[0] != "list" && pos[0] != "get" {
		fmt.Fprint(e.Err, archiveUsage)
		return 2
	}
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine archive: %v\n", err)
		return 2
	}
	client, err := makeClient(e)
	if err != nil {
		fmt.Fprintln(e.Err, "engine archive:", err)
		return 1
	}
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	a := archiveReader{ctx: ctx, e: e, call: call, client: client}
	if pos[0] == "get" {
		err = a.get(pos[1], pos[2], out)
	} else {
		err = a.list(pos[1], asJSON)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine archive:", err)
		return 1
	}
	return 0
}

// archiveFlags reads --json and --out.
func archiveFlags(flags []string) (asJSON bool, out string, err error) {
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "--json":
			asJSON = true
		case "--out":
			if i+1 >= len(flags) {
				return false, "", fmt.Errorf("--out needs a path")
			}
			i++
			out = flags[i]
		default:
			return false, "", fmt.Errorf("unknown flag %s", flags[i])
		}
	}
	return asJSON, out, nil
}

// archiveReader reads the archive through the server.
type archiveReader struct {
	ctx    context.Context
	e      Env
	call   caller
	client control.Client
}

// list prints the archived files of a task or a run: a table or, with
// --json, the index rows.
func (a archiveReader) list(id string, asJSON bool) error {
	e := a.e
	resp, err := a.call(a.ctx, a.client, control.Request{Op: "archive-list", ID: id})
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(e.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(append([]control.ArchiveFile{}, resp.Archive...))
	}
	tw := tabwriter.NewWriter(e.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tFILE\tSIZE\tSTORED\tARCHIVED")
	for _, f := range resp.Archive {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.Run, f.File, control.MemorySize(f.Size), control.MemorySize(f.Stored), f.At.UTC().Format(time.RFC3339))
	}
	return tw.Flush()
}

// get writes one archived file, as it was, to out or standard output, once
// its size and hash match its index row.
func (a archiveReader) get(run, file, out string) error {
	return a.download(control.Request{Op: "archive-get", ID: run, Body: file}, out)
}

// download pins an initiative file's version on the first reply. Both stores
// deliver the same compressed chunks and verify the bytes before writing.
func (a archiveReader) download(req control.Request, out string) error {
	run, file := req.ID, req.Body
	if req.File != nil {
		file = req.File.Name
	}
	var gz []byte
	var row control.ArchiveFile
	for {
		req.After = len(gz)
		resp, err := a.call(a.ctx, a.client, req)
		if err != nil {
			return err
		}
		if req.File != nil && req.Version == 0 {
			if len(resp.Files) != 1 || resp.Files[0].Version < 1 {
				return fmt.Errorf("the server sent no file version")
			}
			req.Version = resp.Files[0].Version
		}
		if resp.Blob == nil || resp.Blob.Offset != len(gz) || len(resp.Blob.Gzip) == 0 && len(gz) < resp.Blob.Total {
			return fmt.Errorf("the server sent no part of %s from byte %d", file, len(gz))
		}
		row = resp.Blob.ArchiveFile
		gz = append(gz, resp.Blob.Gzip...)
		if len(gz) >= resp.Blob.Total {
			break
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(zr, row.Size+1))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != row.Hash || int64(len(data)) != row.Size {
		return fmt.Errorf("%s/%s arrived as %d bytes with hash %s, not the archived %d bytes with hash %s", run, file, len(data), got, row.Size, row.Hash)
	}
	if out == "" {
		_, err = a.e.Out.Write(data)
		return err
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
