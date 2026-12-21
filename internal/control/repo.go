package control

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
)

// The kickoff travels as a shell-quoted argument through tmux. Leave room
// for the rest of the launch command and reject embedded argument terminators.
const maxInstructions = 8 << 10

func instructionField(r Request) error {
	text := r.Item.Instructions
	switch {
	case text == nil:
		return nil
	case r.Op != "edit" && (r.Op != "create" || r.Item.Kind != "repo"):
		return problem(400, "instructions are only for repository creation and edits")
	case len(*text) > maxInstructions || strings.ContainsRune(*text, 0):
		return problem(400, "repository instructions must be at most %d bytes and contain no NUL", maxInstructions)
	// Each of four nested shell quotes on a scoped pane triples the
	// apostrophes. Budget half a Linux argument for the resulting text.
	case len(*text)+(3+9+27+81)*strings.Count(*text, "'") > 64<<10:
		return problem(400, "repository instructions exceed 64 KiB after shell quoting: use fewer single quotes")
	}
	return nil
}

func nonblankInstructions(text *string) *string {
	if text == nil || strings.TrimSpace(*text) == "" {
		return nil
	}
	return text
}

// editRepo keeps repository identity immutable. An edit without instructions
// retains the original requires replacement semantics, including clearing.
func (s Service) editRepo(tx *Tx, a Actor, r Request, old Item) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	rest := r.Item
	rest.Kind, rest.Requires, rest.Instructions = "", nil, nil
	if !reflect.DeepEqual(rest, Item{}) {
		return Response{}, problem(400, "repository identity is immutable: an edit changes only requires and instructions")
	}
	var changes []string
	if r.Item.Instructions == nil || r.Item.Requires != nil {
		old.Requires = r.Item.Requires
		changes = append(changes, "requires: "+cmp.Or(strings.Join(old.Requires, ", "), "none"))
	}
	if r.Item.Instructions != nil {
		old.Instructions = nonblankInstructions(r.Item.Instructions)
		action := "updated"
		if old.Instructions == nil {
			action = "cleared"
		}
		changes = append(changes, "instructions "+action)
	}
	old.Version++
	tx.PutItem(old)
	tx.AppendUpdate(a, r, "edited", strings.Join(changes, "; "), s.now())
	return Response{Item: &old}, nil
}

// Requires are the host capabilities a task of repo needs: the repository's,
// then the task's own, each once.
func Requires(repo, task Item) []string {
	var out []string
	for _, c := range slices.Concat(repo.Requires, task.Requires) {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func validSlug(s string) bool {
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
		for _, c := range p {
			if !slugCharacter(c) {
				return false
			}
		}
	}
	return true
}

func slugCharacter(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
}
