package controlcmd

import (
	"flag"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

func parseFollowUp(args []string, in io.Reader) (control.Request, error) {
	var r control.Request
	fs := flag.NewFlagSet("follow-up", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", control.Secret(), "")
	fs.IntVar(&r.Version, "version", 0, "")
	var path string
	switch {
	case args[0] == "repo" && len(args) >= 4:
		r.Op, r.ID, r.State, args = "repo-follow-ups", args[2], args[3], args[4:]
		if r.State != "on" && r.State != "off" {
			return r, fmt.Errorf("choose on or off")
		}
	case args[0] == "follow-up" && len(args) >= 2:
		r.Op, r.ID, args = "follow-up", args[1], args[2:]
		r.FollowUp = &control.FollowUpRequest{}
		fs.StringVar(&r.FollowUp.Title, "title", "", "")
		fs.StringVar(&r.FollowUp.Fingerprint, "fingerprint", "", "")
		fs.BoolVar(&r.FollowUp.Blocking, "blocking", false, "")
		fs.StringVar(&path, "body-file", "", "")
	default:
		return r, fmt.Errorf("missing follow-up arguments")
	}
	if err := fs.Parse(args); err != nil {
		return r, err
	}
	if fs.NArg() != 0 || r.Version <= 0 || r.Key == "" {
		return r, fmt.Errorf("expected --version and a nonempty request key")
	}
	if f := r.FollowUp; f != nil {
		if f.Title == "" || f.Fingerprint == "" || path == "" {
			return r, fmt.Errorf("provide --title, --fingerprint and --body-file")
		}
		body, err := readRepair(path, in)
		if err != nil {
			return r, err
		}
		f.Body = body
	}
	return r, nil
}

func readRepair(path string, in io.Reader) (string, error) {
	if path == "-" && in == nil {
		return "", fmt.Errorf("no input for repair card")
	}
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer func() { _ = file.Close() }()
		in = file
	}
	b, err := io.ReadAll(io.LimitReader(in, control.MaxRepairBody+1))
	if err != nil {
		return "", err
	}
	if len(b) > control.MaxRepairBody || !utf8.Valid(b) {
		return "", fmt.Errorf("expected UTF-8 repair card of at most %d bytes", control.MaxRepairBody)
	}
	return string(b), nil
}
