package control

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func putFileRequest(id, name string, data []byte) Request {
	return Request{Op: OpFilePut, ID: id, File: &InitiativeFileRequest{Name: name, Upload: Secret(), Size: int64(len(data)), Hash: digest(data), Data: data}}
}

func TestInitiativeFileVersionsShareBlobsAndHideTogether(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	put := putFileRequest(id, "logs/raw", []byte("one"))
	put.Key = Secret()
	first := call(t, s, op, put).Files[0]
	if again := call(t, s, op, put).Files[0]; again != first || first.Version != 1 || first.By != op.Name || first.At != s.now() {
		t.Fatal(again)
	}
	second := call(t, s, op, saveOver(putFileRequest(id, "logs/raw", []byte("two")), 1)).Files[0]
	other := call(t, s, op, putFileRequest(id, "copy", []byte("one"))).Files[0]
	if second.Version != 2 || other.Hash != first.Hash {
		t.Fatal(second, other)
	}
	get := Request{Op: OpFileGet, ID: id, File: &InitiativeFileRequest{Name: put.File.Name}}
	if got := call(t, s, op, get); got.Blob.Hash != second.Hash {
		t.Fatal(got.Blob)
	}
	get.Version = 1
	if got := call(t, s, op, get); got.Blob.Hash != first.Hash {
		t.Fatal(got.Blob)
	}
	get.Version = 3
	reject(t, s, op, get, 404)
	get.Version = 1
	get.After = 999
	reject(t, s, op, get, 400)
	get.After = 0
	rm := Request{Op: OpFileRemove, ID: id, File: get.File}
	call(t, s, op, rm)
	reject(t, s, op, get, 404)
	reject(t, s, op, rm, 404)
	reject(t, s, op, putFileRequest(id, "logs/raw", nil), 409)
	if got := call(t, s, op, Request{Op: OpFileList, ID: id}).Files; len(got) != 1 || got[0] != other {
		t.Fatal(got)
	}
	if got := show(t, s, op, id).FileBytes; got != 9 {
		t.Fatal(got)
	}
	if got := call(t, s, op, Request{Op: OpFileGet, ID: id, File: &InitiativeFileRequest{Name: "copy"}}); got.Blob.Hash != first.Hash {
		t.Fatal(got.Blob)
	}
	rm.Op = OpFileRestore
	call(t, s, op, rm)
	reject(t, s, op, rm, 404)
	if got := call(t, s, op, get).Files[0]; got != first {
		t.Fatal(got)
	}
	storeWrite(t, s, func(tx *Tx) {
		if total := tx.ArchiveTotal(); total != (ArchiveTotal{}) || tx.HasBlob(first.Hash) || len(tx.ArchiveOfRun(id)) > 0 {
			t.Fatal(total)
		}
	})
	entries, err := os.ReadDir(s.Store.ArchiveDir() + "/" + first.Hash[:2])
	if err != nil || len(entries) != 1 || entries[0].Name() != first.Hash+".gz" {
		t.Fatal(entries, err)
	}
}

// saveOver is the save r over the file as it was read at version.
func saveOver(r Request, version int) Request {
	r.Version = version
	return r
}

// A save over a file names the version it was made from, so that no one's
// change goes unseen.
func TestASaveOverAFileNamesTheVersionItWasReadAt(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	put := func(text string) Request { return putFileRequest(id, "notes.md", []byte(text)) }
	refused := func(what string, r Request, reason, says string) {
		t.Helper()
		r.Key = Secret()
		_, err := s.Execute(op, r)
		if p := (*Problem)(nil); !errors.As(err, &p) || p.Status != 409 || p.Reason != reason || !strings.Contains(p.Message, says) {
			t.Errorf("%s: %v, want a refusal for %q that says %q", what, err, reason, says)
		}
	}
	refused("a new file, with a version", saveOver(put("one"), 1), "", "without --version")
	first := put("one")
	first.Key = Secret()
	call(t, s, op, first)
	refused("no version", put("two"), ReasonFileVersion, "save over it with --version 1")
	if got := call(t, s, op, saveOver(put("two"), 1)).Files[0]; got.Version != 2 {
		t.Errorf("the latest version: %+v", got)
	}
	refused("an old version", saveOver(put("three"), 1), ReasonFileVersion, "at version 2, not 1")
	refused("a version to come", saveOver(put("three"), 3), ReasonFileVersion, "at version 2, not 3")
	call(t, s, op, first) // a reply that was lost is asked for again
	call(t, s, op, saveOver(put("three"), 2))

	// An upload in parts counts when it ends: another save came first.
	long := saveOver(putFileRequest(id, "notes.md", make([]byte, ArchiveChunkSize+1)), 3)
	data := long.File.Data
	long.File.Data = data[:ArchiveChunkSize]
	call(t, s, op, long)
	call(t, s, op, saveOver(put("four"), 3))
	long.After, long.File.Data = ArchiveChunkSize, data[ArchiveChunkSize:]
	refused("the last part", long, ReasonFileVersion, "at version 4, not 3")
}

func TestAFileKeepsItsLineUntilItGetsAnother(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	put := func(name, about string, version int) InitiativeFile {
		t.Helper()
		r := saveOver(putFileRequest(in.ID, name, []byte(about+name)), version)
		r.File.About = about
		return call(t, s, op, r).Files[0]
	}
	load := func() (out []string, unlisted int) {
		t.Helper()
		r := call(t, s, op, Request{Op: OpLoad, ID: in.ID})
		for _, f := range r.Files {
			out = append(out, fmt.Sprintf("%s v%d %s", f.Name, f.Version, f.About))
		}
		return out, r.Initiative.Unlisted
	}
	if files, unlisted := load(); len(files) != 0 || unlisted != 0 {
		t.Errorf("an empty index: %v and %d", files, unlisted)
	}
	put("b.md", " How it is built ", 0)
	put("a.md", "What was measured", 0)
	put("raw", "", 0)
	put("b.md", "", 1)
	put("a.md", "What was measured, and where", 1)
	put("gone", "Old", 0)
	call(t, s, op, Request{Op: OpFileRemove, ID: in.ID, File: &InitiativeFileRequest{Name: "gone"}})
	want := []string{"a.md v2 What was measured, and where", "b.md v2 How it is built"}
	if files, unlisted := load(); !slices.Equal(files, want) || unlisted != 1 {
		t.Errorf("the index: %q and %d, want %q and 1", files, unlisted, want)
	}
	for what, about := range map[string]string{"two lines": "a\nb", "a long one": strings.Repeat("é", AboutMax+1)} {
		r := putFileRequest(in.ID, what, nil)
		r.File.About = about
		reject(t, s, op, r, 400)
	}

	// A record from before there were lines still reads, and is only counted.
	storeWrite(t, s, func(tx *Tx) {
		tx.exec("INSERT INTO initiative_files(initiative,name,version,size,data) VALUES(?,?,?,?,?)", in.ID, "old", 1, 3,
			`{"name":"old","version":1,"size":3,"hash":"x","by":"operator","at":"2026-11-07T09:00:00Z"}`)
	})
	if files, unlisted := load(); len(files) != 2 || unlisted != 2 {
		t.Errorf("with an old record: %v and %d", files, unlisted)
	}
	if got := put("old", "Now it has one", 1); got.Version != 2 || got.About != "Now it has one" {
		t.Errorf("saved over: %+v", got)
	}
}

func TestInitiativeFileNamesAndLimits(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	for _, name := range []string{"", "..", "../x", "x/../y", "a/..", "/a", "a//b", "a/./b", "a/", "a\\b", "C:/file", "\x00", "\x1b[2J", " ", ".", strings.Repeat("x", 1025)} {
		reject(t, s, op, putFileRequest(id, name, nil), 400)
	}
	for _, name := range []string{"résumé/notes.md", "a..b", "data/.raw", "<b>.html"} {
		call(t, s, op, putFileRequest(id, name, nil))
	}
	r := putFileRequest(id, "x", []byte("a"))
	r.File.Size = InitiativeFileLimit + 1
	r.Key = Secret()
	if _, err := s.Execute(op, r); err == nil || !strings.Contains(err.Error(), "32 MiB file limit") {
		t.Fatal(err)
	}
	storeWrite(t, s, func(tx *Tx) {
		for v := 1; v <= InitiativeBytesLimit/InitiativeFileLimit; v++ {
			tx.addInitiativeFile(id, InitiativeFile{Name: "large", Version: v, Size: InitiativeFileLimit})
		}
		tx.hideInitiativeFile(id, "large", true)
	})
	r.File.Size = 1
	if _, err := s.Execute(op, r); err == nil || !strings.Contains(err.Error(), "2 GiB initiative limit") {
		t.Fatal(err)
	}
	call(t, s, op, putFileRequest(id, "empty", nil))
}

func TestPartialUploadsAreBoundToOneAuthorAndSwept(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	r := putFileRequest(id, "run", make([]byte, ArchiveChunkSize+1))
	r.File.Data = r.File.Data[:ArchiveChunkSize]
	call(t, s, op, r)
	reject(t, s, op, r, 409)
	r.After = ArchiveChunkSize
	r.File.Data = []byte{1}
	reject(t, s, op, r, 400)
	r.File.Data = []byte{0}
	reject(t, s, Actor{Name: "other", Role: "operator"}, r, 409)
	reject(t, s, op, Request{Op: OpFileGet, ID: id, File: &InitiativeFileRequest{Name: r.File.Name}}, 404)
	if len(call(t, s, op, Request{Op: OpFileList, ID: id}).Files) != 0 {
		t.Fatal("visible before completion")
	}
	now := s.now().Add(filePartLifetime + time.Second)
	s.Now = func() time.Time { return now }
	call(t, s, op, putFileRequest(id, "another", nil))
	reject(t, s, op, r, 409)
	storeWrite(t, s, func(tx *Tx) {
		if tx.stagedBytes(id) != 0 {
			t.Fatal("parts retained")
		}
	})
}

func TestInitiativeFileAndMeasureRights(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	link(t, s, plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	worker, _ := dispatch(t, s, task)
	other := approvedPlan(t, s, repo.ID, "Elsewhere")
	stranger, _ := dispatch(t, s, newTask(t, s, repo.ID, other.ID))
	own := Actor{Name: "session", Role: "worker", Attempt: "a999"}
	storeWrite(t, s, func(tx *Tx) {
		in.Attempt = own.Attempt
		tx.PutItem(in)
		tx.PutAttempt(Attempt{ID: own.Attempt, Item: in.ID, State: "running"})
	})
	f := &InitiativeFileRequest{Name: "raw"}
	m := &Measurement{Name: "time", Value: "1", Unit: "s"}
	for _, r := range []Request{putFileRequest(in.ID, "raw", nil), {Op: OpFileList}, {Op: OpFileGet, File: f}, {Op: OpMeasureAdd, Measure: m}, {Op: OpMeasureTarget, Measure: m}, {Op: OpMeasureList}, {Op: OpFileRemove, File: f}} {
		r.ID = in.ID
		reject(t, s, coordinatorActor, r, 403)
		if !sharedRead(r.Op) {
			reject(t, s, stranger, r, 403)
		}
		call(t, s, worker, r)
		if sharedRead(r.Op) {
			call(t, s, stranger, r)
		}
		if r.Op == OpFilePut {
			r = saveOver(r, 1)
		}
		if r.Op == OpFileRemove {
			call(t, s, op, Request{Op: OpFileRestore, ID: in.ID, File: f})
		}
		call(t, s, own, r)
	}
	undo := Request{Op: OpFileRestore, ID: in.ID, File: f}
	reject(t, s, worker, undo, 403)
	reject(t, s, own, undo, 403)
	call(t, s, op, undo)
	link(t, s, plan.ID, InitiativeLink{}, fieldInitiative)
	call(t, s, worker, Request{Op: OpFileGet, ID: in.ID, File: f})
	reject(t, s, worker, Request{Op: OpFileRemove, ID: in.ID, File: f}, 403)
	reject(t, s, op, Request{Op: OpFilePut, ID: in.ID}, 400)
	reject(t, s, op, Request{Op: OpInitiative, ID: in.ID, File: f}, 400)
	reject(t, s, op, Request{Op: OpInitiative, ID: in.ID, Measure: m}, 400)
}

func TestInitiativeMeasureHistoryAndTargets(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	now := s.now()
	s.Now = func() time.Time { return now }
	add := func(value string) Measurement {
		m := Measurement{Name: "latency", Value: value, Unit: "ms", Host: "bench", Commit: "abc", Conditions: "cold", Command: "run", File: "raw"}
		return call(t, s, op, Request{Op: OpMeasureAdd, ID: id, Measure: &m}).Measurements[0]
	}
	target := Request{Op: OpMeasureTarget, ID: id, Measure: &Measurement{Name: "latency", Value: "8", Unit: "ms"}}
	call(t, s, op, target)
	if got := show(t, s, op, id).Measures[0]; got.Target != "8" || got.Now != "" || !got.At.IsZero() {
		t.Fatal(got)
	}
	call(t, s, op, putFileRequest(id, "raw", nil))
	first := add("18.0")
	call(t, s, op, saveOver(putFileRequest(id, "raw", nil), 1))
	add("14")
	now = now.Add(time.Hour)
	last := add("12")
	target.Measure.Value = "10"
	call(t, s, op, target)
	if got := show(t, s, op, id).Measures[0]; got != (MeasureSummary{Name: "latency", Unit: "ms", Start: "18.0", Now: "12", At: now, Target: "10"}) {
		t.Fatal(got)
	}
	if first.FileVersion != 1 || last.FileVersion != 2 || last.Sequence != 3 || last.Command != "run" {
		t.Fatal(first, last)
	}
	if got := call(t, s, op, Request{Op: OpMeasureList, ID: id, Body: "latency"}).Measurements; len(got) != 4 || got[1] != first || got[3] != last {
		t.Fatal(got)
	}
	target.Measure.Unit = "s"
	reject(t, s, op, target, 409)
	target.Measure.Unit = "ms"
	target.Measure.Command = "run"
	reject(t, s, op, target, 400)
	for _, bad := range []Measurement{{}, {Name: "x", Unit: "s", Value: "NaN"}, {Name: "x", Unit: "s", Value: "Inf"}, {Name: "x", Unit: "s", Value: "1", By: "spoof"}, {Name: "x", Unit: "s", Value: "1", Conditions: strings.Repeat("x", 8193)}} {
		reject(t, s, op, Request{Op: OpMeasureAdd, ID: id, Measure: &bad}, 400)
	}
	m := Measurement{Name: "speed", Unit: "m/s", Value: "0", File: "other"}
	reject(t, s, op, Request{Op: OpMeasureAdd, ID: id, Measure: &m}, 404)
	m.File = ""
	call(t, s, op, Request{Op: OpMeasureAdd, ID: id, Measure: &m})
	if got := show(t, s, op, id).Measures; len(got) != 2 || got[1].Start != "0" || got[1].Target != "" {
		t.Fatal(got)
	}
}
