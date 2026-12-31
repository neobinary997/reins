package coding

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestLongLogControls(t *testing.T) {
	const dir = "baselines/v04-long-log/"
	for _, variant := range []string{"reference", "regression"} {
		var cfg experimentConfig
		if err := readJSON("configs/long-log-"+variant+".json", &cfg); err != nil {
			t.Fatal(err)
		}
		var a experimentArchive
		result, err := a.load(dir + variant + ".json")
		if err != nil || a.Config != cfg || a.Inputs != nil || a.Budget != nil || len(result.Samples) != 1 || a.WallNS == nil {
			t.Fatalf("%s: inconsistent archive: %v", variant, err)
		}
		s := result.Samples[0]
		d := a.Diagnostics[s.RunID]
		if s.Report == nil || s.Report.Summary.ToolsStarted != 4 || d.Requests == nil || d.Requests.Calls != 5 ||
			d.Requests.Changed != 0 || d.Reads == nil || d.Reads.Calls != 2 || d.FirstPublicPassStep != 4 {
			t.Fatalf("%s: unexpected diagnostics: %+v", variant, d)
		}
	}
	var out bytes.Buffer
	if err := RunCLI(context.Background(), "", []string{"compare", dir + "reference.json", dir + "regression.json"}, &out); err != nil ||
		!strings.Contains(out.String(), "change=regressed acceptance_tests=pass->fail status=completed->completed") ||
		strings.Count(out.String(), "pairs=0 total=unknown") != 3 {
		t.Fatalf("comparison: %v %s", err, out.String())
	}
}
