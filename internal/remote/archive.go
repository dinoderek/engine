package remote

import (
	"fmt"

	"github.com/dinoderek/engine/internal/hostops"
)

// Archive has the host read a run's files for the run archive (the archive
// op), with its summary when asked.
func Archive(client Client, r hostops.ArchiveRequest) (hostops.Archived, error) {
	switch c := client.(type) {
	case Local:
		return hostops.Archive(c.Deps, r)
	case SSH:
		args := []string{"--run-id", r.RunID}
		if r.Summary {
			args = append(args, "--summary")
		}
		if r.Keyed {
			args = append(args, "--keyed")
		}
		var reply hostops.Archived
		return reply, c.callOp("archive", args, &reply)
	default:
		if c, ok := client.(interface {
			Archive(hostops.ArchiveRequest) (hostops.Archived, error)
		}); ok {
			return c.Archive(r)
		}
		return hostops.Archived{}, fmt.Errorf("host client does not archive runs")
	}
}
