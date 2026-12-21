package controlcmd

import (
	"flag"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

func repoFlags(fs *flag.FlagSet, r *control.Request, in io.Reader) {
	fs.Func("requires", "", func(v string) error {
		r.Item.Requires = words(v)
		if r.Item.Kind == "repo" && r.Op == "edit" && v == "" {
			// An explicit clear must survive JSON even alongside instructions.
			r.Item.Requires = []string{}
		}
		return nil
	})
	if r.Item.Kind != "repo" || (r.Op != "create" && r.Op != "edit") {
		return
	}
	set := func(text string) error {
		if r.Item.Instructions != nil {
			return fmt.Errorf("give repository instructions only once")
		}
		if !utf8.ValidString(text) {
			return fmt.Errorf("repository instructions must be UTF-8")
		}
		r.Item.Instructions = &text
		return nil
	}
	fs.Func("instructions", "", set)
	fs.Func("instructions-file", "", func(path string) error {
		text, err := readText(path, in)
		if err != nil {
			return err
		}
		return set(text)
	})
}
