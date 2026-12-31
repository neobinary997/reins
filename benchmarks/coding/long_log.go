package coding

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	longLogSuite  = "long-log-v1"
	longLogCase   = "eval-snapshot-long-log"
	longLogSource = "eval-snapshot-isolation"
	logFailure    = "ERROR eval.Evaluate: second check saw different evidence after caller buffer reuse (single goroutine)"
)

// Keep the derived case out of the historical suite. Both repairs and
// independent tests come from the original fixture, never the log.
func suiteTasks(dir, suite string) ([]task, error) {
	switch suite {
	case "":
		return loadTasks(dir)
	case longLogSuite:
		spec, err := loadTask(filepath.Join(dir, longLogSource))
		if err != nil {
			return nil, err
		}
		spec.ID = longLogCase
		spec.Prompt = `Read the entire incident.log with read_file. Diagnose the application error
in this log and fix the underlying issue in the eval package. Each check
must be free to modify its own input without affecting the caller or other
checks. Preserve the public API, invalid input handling, check errors and
cancellation. Run the existing tests with go test ./eval.`
		return []task{spec}, nil
	default:
		return nil, fmt.Errorf("unknown coding suite %q", suite)
	}
}

func (spec task) fixtureID() string {
	if spec.ID == longLogCase {
		return longLogSource
	}
	return spec.ID
}

// A deterministic, read-only application log that fits in one read_file.
func incidentLog() string {
	var log strings.Builder
	for i := 1; i <= 400; i++ {
		if i == 201 {
			log.WriteString(logFailure + "\n")
		}
		fmt.Fprintf(&log, "INFO request=%04d check=latency status=ok elapsed_ms=%d\n", i, i%17+1)
	}
	return log.String()
}
