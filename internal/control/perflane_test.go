package control

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// timedTests are the tests that enforce the store's performance targets when
// the race detector is off. Naming them by function value means a rename
// fails to compile here instead of leaving the perf lane matching nothing.
var timedTests = []func(*testing.T){
	TestStoreAnswersWithinItsPerformanceTargets,
	TestOpeningWithTenTimesTheHistoryStaysWithinTheBound,
}

// TestPerfLaneRunsEveryTimedTest guards the perf lane in scripts/lanes.tsv:
// go test -run that matches nothing passes without timing anything.
func TestPerfLaneRunsEveryTimedTest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "lanes.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	pattern := ""
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] != "perf" {
			continue
		}
		args := strings.Fields(f[3])
		for i, a := range args {
			if a == "-run" && i+1 < len(args) {
				pattern = args[i+1]
			}
		}
	}
	if pattern == "" {
		t.Fatal("scripts/lanes.tsv has no perf lane with a -run pattern")
	}
	run := regexp.MustCompile(pattern)
	for _, test := range timedTests {
		full := runtime.FuncForPC(reflect.ValueOf(test).Pointer()).Name()
		name := full[strings.LastIndex(full, ".")+1:]
		if !run.MatchString(name) {
			t.Errorf("the perf lane's -run %q skips %s", pattern, name)
		}
	}
}
