package gatewrite

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// BenchmarkCapture builds a capture of 63,000 cases in 4,200 class files,
// with and without a marker. Run it with -benchmem to see what observing
// adds, and its payload's size.
func BenchmarkCapture(b *testing.B) {
	const classes, each = 4200, 15
	files := map[string]string{
		summaryAt:  "Run started: 2026-12-19T20:15:00Z\n- PASS backend (8s)\nRun elapsed: 9s\nRun result: PASS\nCapture ID: sample_1\n",
		ConfigFile: report(`lane = "backend"`, `format = "junit-xml"`, `path = "reports/TEST-*.xml"`),
		MarkerPath: marked(`"sample_1"`, `"test"`, fmt.Sprintf(`[{"name":"backend","reports":%d}]`, classes)),
	}
	for c := range classes {
		class := fmt.Sprintf("com.example.service.module%d.Class%dTest", c%60, c)
		var text strings.Builder
		fmt.Fprintf(&text, "<testsuite name=%q time=\"1\">\n", class)
		for i := range each {
			fmt.Fprintf(&text, "<testcase name=\"handles the case number %d()\" classname=%q time=\"%.3f\"/>\n", i, class, float64((c*31+i*17)%900)/1000)
		}
		text.WriteString("<system-out><![CDATA[" + strings.Repeat("log line\n", 40) + "]]></system-out></testsuite>\n")
		files["reports/TEST-"+class+".xml"] = text.String()
	}
	for _, name := range []string{"plain", "marked"} {
		b.Run(name, func(b *testing.B) {
			if name == "plain" {
				marker := files[MarkerPath]
				delete(files, MarkerPath)
				defer func() { files[MarkerPath] = marker }()
			}
			root := worktree(b, files)
			publish(b, root)
			b.ResetTimer()
			for b.Loop() {
				_, got, err := observed(b, root, nil)
				if err != nil || (got != nil) != (name == "marked") {
					b.Fatal(err)
				}
				if got != nil {
					b.ReportMetric(float64(len(got.Payload)), "payload-bytes")
					if set, err := gate.DecodeObservations(got.Payload, nil); err != nil || set.Cases != classes*each {
						b.Fatal(set.Cases, err)
					}
				}
			}
		})
	}
}
