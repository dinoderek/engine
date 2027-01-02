package controlcmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

// loadText is `engine initiative load`: the brief and the index.
func loadText(out control.Response) string {
	v := out.Initiative
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s — %s (version %d)\n\nBrief\n\n", cmp.Or(v.Item.Name, v.Item.ID), summaryText(v.Item.Title), v.Item.State, v.Item.Version)
	if v.Brief != nil {
		b.WriteString(markdownText(v.Brief.Body))
	} else {
		fmt.Fprintf(&b, "   None yet: engine initiative brief %s --file <path|-> --version %d writes one.\n", v.Item.ID, v.Item.Version)
	}
	b.WriteString("\nDocuments\n")
	for _, f := range out.Files {
		fmt.Fprintf(&b, "   %s — %s (version %d, %s)\n", summaryText(f.Name), summaryText(f.About), f.Version, f.At.UTC().Format("02 Jan 2006"))
		if f.Superseded != nil {
			fmt.Fprintf(&b, "      %s\n", supersededText(f.Superseded))
		}
	}
	if len(out.Files) == 0 {
		b.WriteString("   None with an --about line.\n")
	} else {
		fmt.Fprintf(&b, "Read one with engine initiative file get %s <name>, once the work needs it.\n", v.Item.ID)
	}
	if n := v.Unlisted; n > 0 {
		what := "files have"
		if n == 1 {
			what = "file has"
		}
		fmt.Fprintf(&b, "%d %s no line: engine initiative file list %s\n", n, what, v.Item.ID)
	}
	return b.String()
}

// outcomesText is `engine initiative outcomes`.
func outcomesText(v control.InitiativeView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s — %s\n", cmp.Or(v.Item.Name, v.Item.ID), summaryText(v.Item.Title), v.Item.State)
	if len(v.Outcomes) == 0 {
		b.WriteString("\nNo plan has ended, and no task is finished.\n")
	}
	for _, p := range v.Outcomes {
		b.WriteByte('\n')
		if p.Ended && p.Result == "" {
			p.Result = "not recorded"
		}
		if p.Ended && p.Lesson == "" {
			p.Lesson = "not recorded"
		}
		printInitiativePlan(&b, p.InitiativePlan)
		for _, t := range p.Tasks {
			fmt.Fprintf(&b, "      %s  %s — %s\n", cmp.Or(t.Name, t.ID), summaryText(t.Title), cmp.Or(summaryText(t.Result), "no result line"))
		}
	}
	return b.String()
}

// get writes the file, and says on standard error which version it is, which a
// save over it takes, and what supersedes it.
func (c recordCommand) get(a archiveReader) error {
	var got control.InitiativeFile
	call := a.call
	a.call = func(ctx context.Context, client control.Client, r control.Request) (control.Response, error) {
		out, err := call(ctx, client, r)
		if err == nil && len(out.Files) == 1 {
			got = out.Files[0]
		}
		return out, err
	}
	if err := a.download(c.req, c.path); err != nil {
		return err
	}
	text := fmt.Sprintf("%s is version %d: to save over it, --version %d\n", summaryText(c.req.File.Name), got.Version, got.Version)
	if r := got.Superseded; r != nil {
		text += fmt.Sprintf("This version is %s (supersession %d, by %s: %s)\n", supersededText(r), r.Mark, summaryText(r.By), summaryText(r.Why))
	}
	_, err := io.WriteString(a.e.Err, text)
	return err
}

// changedSince is the refusal of a save that was not made from the latest
// version, with what changed since the one it was made from.
func (c recordCommand) changedSince(a archiveReader, refusal error) error {
	p, ok := errors.AsType[*control.Problem](refusal)
	if !ok || p.Reason != control.ReasonFileVersion || c.req.Version == 0 {
		return refusal
	}
	read := func(version int) ([]byte, error) {
		data, _, err := control.Download(control.Request{Op: control.OpFileGet, ID: c.req.ID, Version: version, File: &control.InitiativeFileRequest{Name: c.req.File.Name}},
			func(r control.Request) (control.Response, error) { return a.call(a.ctx, a.client, r) })
		return data, err
	}
	was, err := read(c.req.Version)
	if err != nil {
		return fmt.Errorf("%w\nCannot read version %d to show what changed: %w", refusal, c.req.Version, err)
	}
	is, err := read(0)
	if err != nil {
		return fmt.Errorf("%w\nCannot read the latest version to show what changed: %w", refusal, err)
	}
	if !utf8.Valid(was) || !utf8.Valid(is) {
		return fmt.Errorf("%w\nIt is no text: %d bytes at version %d, %d bytes now", refusal, len(was), c.req.Version, len(is))
	}
	return fmt.Errorf("%w\nWhat changed since version %d:\n%s", refusal, c.req.Version, strings.TrimSuffix(difference(string(was), string(is)), "\n"))
}
