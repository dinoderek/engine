package upgrade

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

// stampLayout names a backup, <stamp>.db: its upgrade's start, in UTC.
const stampLayout = "20060102T150405Z"

// The rule: an upgrade keeps the newest keepNewest backups, and the last
// one of each of the keepWeeks most recent ISO weeks, in UTC, that have one.
const (
	keepNewest = 3
	keepWeeks  = 4
)

// pruning is what became of the old backups.
type pruning struct {
	// skipped is why none was removed, when the rule was not applied.
	skipped       string
	kept, removed []string
	// failed are the backups that could not be removed, each with why.
	failed []string
	// freed is the space the removal gave back, in KiB; measured is false
	// when it is unknown.
	freed    uint64
	measured bool
}

var backupName = regexp.MustCompile(`^(?:backups/)?([0-9]{8}T[0-9]{6}Z)\.db$`)

// backupStamps are the stamps of the backups among names, newest first. Any
// name the upgrade does not write is left out.
func backupStamps(names []string) []string {
	var out []string
	for _, name := range names {
		m := backupName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if _, err := time.Parse(stampLayout, m[1]); err == nil {
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return slices.Compact(out)
}

// applyRule splits stamps, newest first, into the backups the rule keeps
// and the rest. made, the running upgrade's own, is always kept.
func applyRule(stamps []string, made string) (keep, remove []string) {
	weeks := map[[2]int]bool{}
	for i, stamp := range stamps {
		at, _ := time.Parse(stampLayout, stamp)
		year, week := at.ISOWeek()
		last := !weeks[[2]int{year, week}] && len(weeks) < keepWeeks
		if last {
			weeks[[2]int{year, week}] = true
		}
		if last || i < keepNewest || stamp == made {
			keep = append(keep, stamp)
		} else {
			remove = append(remove, stamp)
		}
	}
	return keep, remove
}

// listBackups prints the files that may be backups; the rule reads their
// names.
const listBackups = `set -e
cd "` + serverDir + `"
if test -d backups; then find backups -maxdepth 1 -type f -name '*.db'; fi`

// backups are the stamps of the server's backups, newest first.
func (f *fleet) backups() ([]string, error) {
	res, err := f.shell(f.server).Timed(f.d.Context, f.timing(f.server.Name), "list backups").Sh(listBackups, "")
	if err != nil || res.Code != 0 {
		return nil, fmt.Errorf("%s", whyOf(res, err))
	}
	return backupStamps(res.Lines()), nil
}

func (f *fleet) pruneAction() action {
	show := fmt.Sprintf("remove old backups: the newest %d stay, and the last of each of the %d most recent weeks that have one", keepNewest, keepWeeks)
	return action{where: f.where(f.server), show: show, do: f.prune}
}

// prune removes the backups the rule does not keep. It is the last step, so
// an upgrade that stopped early never comes here. A removal that fails is
// reported and leaves nothing open.
func (f *fleet) prune(out io.Writer) bool {
	f.pruned = &pruning{}
	stamps, err := f.prunable()
	if err != nil {
		f.pruned.skipped = err.Error()
		f.note(out, "no backup is removed: %v", err)
		return true
	}
	keep, remove := applyRule(stamps, f.stamp)
	f.pruned.kept = keep
	if len(remove) == 0 {
		return true
	}
	op := harness.SetupCommand{Operation: "remove old backups", Line: pruneLine(remove), Limit: 10 * time.Minute}
	res, err := f.shell(f.server).Timed(f.d.Context, f.timing(f.server.Name), op.Operation).Run(op)
	f.pruned.read(res.Lines(), remove, whyOf(res, err))
	for _, why := range f.pruned.failed {
		f.note(out, "backup not removed: %s", why)
	}
	return true
}

// prunable are the server's backups, or why none may be removed: something
// is open other than the setup of a host that is not the server's, the server does not answer now,
// or the backup just made is not listed.
func (f *fleet) prunable() ([]string, error) {
	if !f.backedUp || !f.answered || len(f.opens) > 0 || f.results[f.server.Name].open != "" {
		return nil, errors.New("the upgrade left an item open")
	}
	if err := f.serverCall(f.d.Context, "check control server", f.d.Answers); err != nil {
		return nil, fmt.Errorf("the server does not answer: %w", err)
	}
	stamps, err := f.backups()
	if err != nil {
		return nil, fmt.Errorf("cannot list them: %w", err)
	}
	if !slices.Contains(stamps, f.stamp) {
		return nil, fmt.Errorf("the backup just made, %s.db, is not listed", f.stamp)
	}
	return stamps, nil
}

// pruneLine removes each backup, its archive first, so that one that fails
// halfway is still listed the next time. An archive shares its files with
// other backups and the server's own archive by hard link, which du counts
// once, so the space freed is the difference between two measures of both.
func pruneLine(stamps []string) string {
	return fmt.Sprintf(`set -e
cd "%s"
measure() { if test -d archive; then du -sk archive backups; else du -sk backups; fi 2>/dev/null || :; }
measure
for b in %s; do
if why=$(rm -rf "backups/$b.db.archive" 2>&1 && rm -f "backups/$b.db" 2>&1); then echo "removed $b"
else echo "failed $b $(echo "$why" | head -n 1)"; fi
done
measure`, serverDir, strings.Join(stamps, " "))
}

// read takes what pruneLine printed of the removal of stamps. A backup it
// says nothing of failed for the command's own reason, why.
func (p *pruning) read(lines, stamps []string, why string) {
	var before, after []string
	said := map[string]bool{}
	for _, line := range lines {
		what, rest, _ := strings.Cut(line, " ")
		stamp, reason, _ := strings.Cut(rest, " ")
		switch {
		case what == "removed":
			p.removed = append(p.removed, stamp)
			said[stamp] = true
		case what == "failed":
			p.failed = append(p.failed, stamp+".db: "+reason)
			said[stamp] = true
		case len(said) == 0:
			before = append(before, line)
		default:
			after = append(after, line)
		}
	}
	for _, stamp := range stamps {
		if !said[stamp] {
			p.failed = append(p.failed, stamp+".db: "+why)
		}
	}
	was, errWas := diskUsage(before)
	is, errIs := diskUsage(after)
	if errWas == nil && errIs == nil && len(before) > 0 && len(before) == len(after) {
		p.measured, p.freed = true, was-min(was, is)
	}
}

// report prints what became of the old backups.
func (p *pruning) report(out io.Writer) {
	if p == nil {
		return
	}
	if p.skipped != "" {
		fmt.Fprintf(out, "old backups: none removed; %s\n", p.skipped)
		return
	}
	freed := ""
	switch {
	case p.measured:
		freed = fmt.Sprintf(", %d KiB freed", p.freed)
	case len(p.removed) > 0:
		freed = ", space freed unknown"
	}
	fmt.Fprintf(out, "old backups: %d removed%s; %d kept\n", len(p.removed), freed, len(p.kept))
	for _, stamp := range p.removed {
		fmt.Fprintf(out, "  removed %s.db\n", stamp)
	}
	for _, why := range p.failed {
		fmt.Fprintf(out, "  not removed %s\n", why)
	}
}

// printPrune is the dry run's list of the backups that would go and stay,
// the one the upgrade would make included.
func (f *fleet) printPrune(out io.Writer) {
	stamps, err := f.backups()
	if err != nil {
		fmt.Fprintf(out, "old backups: cannot list them: %v\n", err)
		return
	}
	keep, remove := applyRule(backupStamps(append(dbNames(stamps), f.stamp+".db")), f.stamp)
	fmt.Fprintf(out, "old backups: %d would be removed, %d kept\n", len(remove), len(keep))
	for _, name := range dbNames(remove) {
		fmt.Fprintf(out, "  remove %s\n", name)
	}
	for _, name := range dbNames(keep) {
		if name == f.stamp+".db" {
			name += ", the one it makes"
		}
		fmt.Fprintf(out, "  keep %s\n", name)
	}
}

func dbNames(stamps []string) []string {
	out := make([]string, len(stamps))
	for i, stamp := range stamps {
		out[i] = stamp + ".db"
	}
	return out
}
