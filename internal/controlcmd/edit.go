package controlcmd

import (
	"flag"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
)

// editFlagFields is the field each flag of a plan or task edit sets.
var editFlagFields = map[string]string{"title": "title", "body": "body", "body-file": "body", "depends": "depends", "requires": "requires",
	"harness": "harness", "tier": "tier", "api-key-name": "api_key_name",
	"initiative": "initiative", "idea": "idea", "order": "order", "result": "result", "lesson": "lesson"}

// editFlags names the fields a plan or task edit's flags set, so the others
// keep their value; an empty flag clears its field. A lone --priority is the
// priority operation, which leaves the card alone.
func editFlags(fs *flag.FlagSet, r *control.Request) error {
	if r.Op != "edit" || r.Item.Kind == "repo" {
		return nil
	}
	var err error
	pin := false
	fs.Visit(func(f *flag.Flag) {
		field, ok := editFlagFields[f.Name]
		switch {
		case r.Item.Kind == "task" && (f.Name == "plan" || f.Name == "alone"):
			if f.Name == "plan" && f.Value.String() == "" || f.Name == "alone" && f.Value.String() != "true" {
				err = fmt.Errorf("invalid --%s", f.Name)
			}
			r.Set = append(r.Set, f.Name)
		case ok:
			r.Set = append(r.Set, field)
		case f.Name == "pin-reason":
			pin = true
		case f.Name == "version", f.Name == "request-key", f.Name == "priority", f.Name == "server", f.Name == "json":
		default:
			err = fmt.Errorf("an edit cannot change --%s", f.Name)
		}
	})
	switch {
	case fs.Lookup("alone") != nil && fs.Lookup("alone").Value.String() == "true" && r.Item.Plan != "":
		return fmt.Errorf("--alone and --plan cannot be combined")
	case err != nil || len(r.Set) > 0:
		return err
	case pin:
		return fmt.Errorf("--pin-reason requires --harness")
	case r.Item.Priority == "":
		return fmt.Errorf("an edit names at least one field to change")
	}
	r.Op = "priority"
	return nil
}
