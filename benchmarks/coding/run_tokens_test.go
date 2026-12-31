package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
)

func TestRunTokenThreshold(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"r%d","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"eval/check.go\"}"}}]}}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`, n)
	}))
	defer server.Close()
	t.Setenv("DASHSCOPE_BASE_URL", server.URL)
	t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
	repo := batchFixture(t, "one", "two").repo
	var base batch.Result
	for _, limit := range []int{5, 10} {
		calls.Store(0)
		cfg := filepath.Join(repo, fmt.Sprintf("threshold-%d.json", limit))
		path := cfg + ".out"
		body := fmt.Sprintf(`{"maxRunTokens":%d,`, limit) + liveTestConfig[1:]
		if err := writeNewFile(cfg, body); err != nil {
			t.Fatal(err)
		}
		if err := runCLI(ctx, repo, []string{"run", "-live", "-max-tokens", "30", "-config", cfg, "-out", path, "-inputs"}, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		var a experimentArchive
		result, err := a.load(path)
		if err != nil || len(result.Samples) != 2 || int(calls.Load()) != 2*limit/5 || a.Budget.InputTokens+a.Budget.OutputTokens != int64(2*limit) {
			t.Fatalf("limit=%d calls=%d budget=%+v err=%v", limit, calls.Load(), a.Budget, err)
		}
		if !strings.HasSuffix(result.Variant, runBudgetVariant) {
			t.Fatalf("variant=%s", result.Variant)
		}
		for _, s := range result.Samples {
			legacy := runBudgetVariant == "-app-limit"
			if legacy && (s.StopReason != "context_canceled" || a.Inputs[s.RunID].Trace.Metadata["codingbench.stop"] != "token_limit") ||
				!legacy && s.StopReason != "token_limit" {
				t.Fatalf("wrong application or SDK cause: %s", s.StopReason)
			}
			if s.Status != batch.Completed || s.Outcome != eval.CaseFailed || s.Report == nil || s.Report.Summary.ModelCalls != limit/5 ||
				s.Report.Results[0].Status != eval.Fail || s.Report.Results[1].Status != eval.Pass || s.Report.Results[2].Status != eval.Pass {
				t.Fatalf("sample=%+v report=%+v", s, s.Report)
			}
		}
		if limit == 5 {
			base = result
		} else if _, err := batch.Compare(base, result); !errors.Is(err, eval.ErrInvalidInput) {
			t.Fatalf("compared different limits: %v", err)
		}
		raw := string(read(t, path))
		corrupt := strings.Replace(raw, fmt.Sprintf(`"maxRunTokens": %d`, limit), `"maxRunTokens": 20`, 1)
		if raw == corrupt {
			t.Fatal("missing config")
		}
		if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadExperiment(path); err == nil {
			t.Fatal("accepted mismatched threshold")
		}
	}
}

func TestRunTokenConfiguration(t *testing.T) {
	for _, field := range []string{`0`, `-1`, `null`, `1,"maxRunTokens":2`, `"5"`} {
		var cfg experimentConfig
		if err := json.Unmarshal([]byte(`{"maxRunTokens":`+field+","+liveTestConfig[1:]), &cfg); err == nil {
			t.Fatalf("accepted %s", field)
		}
	}
	var cfg experimentConfig
	body := strings.Replace(liveTestConfig, `"model":"fake-model"`, `"scripted":"reference","maxRunTokens":10`, 1)
	if err := json.Unmarshal([]byte(body), &cfg); err == nil {
		t.Fatal("accepted scripted budget without usage")
	}
}
