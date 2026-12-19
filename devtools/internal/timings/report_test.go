package timings

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func report(t *testing.T, rows []Row, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := Report(Runs(rows, Default), args, Default, "", &out)
	return code, out.String()
}

func wantReport(t *testing.T, rows []Row, wantCode int, args []string, contains ...string) {
	t.Helper()
	code, out := report(t, rows, args...)
	if code != wantCode {
		t.Errorf("%v: exit %d, want %d\n%s", args, code, wantCode, out)
	}
	for _, c := range contains {
		if !strings.Contains(out, c) {
			t.Errorf("%v: output lacks %q:\n%s", args, c, out)
		}
	}
}

func TestReportArguments(t *testing.T) {
	rows := quietHistory(1)
	wantReport(t, rows, 2, nil, "usage: ./dev timings")
	wantReport(t, nil, 0, []string{"runs"}, "no runs recorded")
	for _, args := range [][]string{{"nope"}, {"trend"}, {"drift", "3"}, {"runs", "1", "2"}} {
		wantReport(t, rows, 2, args, "usage: ./dev timings")
	}
	wantReport(t, rows, 2, []string{"runs", "0"}, `"0" is not a positive count`)
	wantReport(t, rows, 2, []string{"slow", "x"}, `"x" is not a positive count`)
}

func TestReportRunsAndSlow(t *testing.T) {
	rows := append(quietHistory(3), runRows(3, 50, 9, Row{Baseline: true, Load1: 8})...)
	wantReport(t, rows, 0, []string{"runs", "2"}, "r02", "quiet", "r03", "contended: host busy")
	code, out := report(t, rows, "runs", "1")
	if code != 0 || strings.Contains(out, "r02") {
		t.Errorf("runs 1 = %s", out)
	}
	// The last run is contended, so its lanes' quiet runs are the sample.
	wantReport(t, rows, 0, []string{"slow"}, "Median of 3 quiet run(s) on h, lanes unit", "10.00s  run", "10.00s  lane unit", "1.00s  test m TestX")
	other := runRows(9, 5, 1, Row{Baseline: true, Load1: 8})
	other[0].Lanes = "lint"
	wantReport(t, append(rows, other...), 0, []string{"slow"}, "no quiet run with lanes lint yet")
}

func TestReportTrend(t *testing.T) {
	rows := append(quietHistory(3), Row{Kind: KindTest, Run: "r00", Name: "n TestX"})
	wantReport(t, rows, 0, []string{"trend", "unit", "2"}, "lane unit", "r01", "r02")
	code, out := report(t, rows, "trend", "unit", "2")
	if code != 0 || strings.Contains(out, "r00") || strings.Index(out, "r01") > strings.Index(out, "r02") {
		t.Errorf("trend unit 2 =\n%s", out)
	}
	wantReport(t, rows, 1, []string{"trend", "TestZ"}, `nothing recorded is named "TestZ"`)
	wantReport(t, rows, 2, []string{"trend", "TestX"}, "matches 2 measurements", "test n TestX")
}

func TestReportStragglers(t *testing.T) {
	rows := append(quietHistory(5), runRows(5, 30, 1, Row{Baseline: true}, Row{Load1: 4, Top: []string{"90% 7 java"}})...)
	wantReport(t, rows, 0, []string{"stragglers"}, "peak load 1.00 per CPU", "busiest at", "90% 7 java", "lane unit", "+200%")
	code, out := report(t, rows, "stragglers", "2")
	if code != 0 || !strings.Contains(out, "r04") || !strings.Contains(out, "no stragglers") {
		t.Errorf("stragglers 2 =\n%s", out)
	}
}

func TestReportDrift(t *testing.T) {
	wantReport(t, quietHistory(5), 0, []string{"drift"}, "fewer than 5 earlier quiet runs")
	wantReport(t, quietHistory(6), 0, []string{"drift"}, "no run, lane or package drifted 20% or more")
	testOnly := append(quietHistory(5), runRows(5, 10, 9)...)
	wantReport(t, testOnly, 0, []string{"drift"}, "Tests that moved (hints", "test m TestX", "no run, lane or package drifted")
	drifted := append(quietHistory(5), runRows(5, 12.5, 1)...)
	wantReport(t, drifted, 1, []string{"drift"}, "Drifted:", "+25%", "2 measurement(s) moved 20% or more", "state it in the PR")
	failed := append(quietHistory(5), runRows(5, 50, 1)...)
	failed[len(failed)-5].Result = "fail"
	wantReport(t, failed, 0, []string{"drift"}, "the last run failed")
	// Another session's run after this checkout's: drift judges this one.
	var interleaved []Row
	interleaved = append(interleaved, quietHistory(5)...)
	interleaved = append(interleaved, runRows(5, 12.5, 1)...)
	interleaved = append(interleaved, runRows(6, 10, 1)...)
	var out bytes.Buffer
	if code := Report(Runs(interleaved, Default), []string{"drift"}, Default, "r05", &out); code != 1 || !strings.Contains(out.String(), "r05") {
		t.Errorf("local drift: exit %d\n%s", code, out.String())
	}
	out.Reset()
	if code := Report(Runs(interleaved, Default), []string{"drift"}, Default, "gone", &out); code != 0 || !strings.Contains(out.String(), "not in the host's history") {
		t.Errorf("unknown local run: exit %d\n%s", code, out.String())
	}
	pkgOnly := quietHistory(5)
	for n := range 5 {
		pkgOnly = append(pkgOnly, Row{Kind: KindPackage, Run: fmt.Sprintf("r%02d", n), Name: "m", Seconds: 5})
	}
	pkgOnly = append(pkgOnly, runRows(5, 10, 1)...)
	pkgOnly = append(pkgOnly, Row{Kind: KindPackage, Run: "r05", Name: "m", Seconds: 8})
	wantReport(t, pkgOnly, 1, []string{"drift"}, "package m", "1 measurement(s) moved")
	busy := append(quietHistory(5), runRows(5, 50, 1, Row{OtherRuns: 1})...)
	wantReport(t, busy, 0, []string{"drift"}, "the last run was contended")
}
