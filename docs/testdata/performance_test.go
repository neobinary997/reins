// Standalone benchmarks for the performance review. All model replies are local.
package review_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

// localChat keeps request encoding and response decoding, without network latency.
type localChat struct {
	requests  int
	toolBytes int64
}

func (c *localChat) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	if _, err := io.Copy(io.Discard, req.Body); err != nil {
		return nil, err
	}
	c.requests++
	body := `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`
	if c.requests%2 == 1 {
		body = `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"read","arguments":"{}"}}]}}]}`
	} else if req.ContentLength < c.toolBytes {
		return nil, fmt.Errorf("second request is missing tool output")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func BenchmarkCapture(b *testing.B) {
	for _, size := range []int{1, 64, 1024} {
		data := strings.Repeat("x", size<<10)
		read := reins.Tool{
			Definition: reins.ToolDefinition{Name: "read"},
			Execute:    func(context.Context, json.RawMessage) (string, error) { return data, nil },
		}
		local := reins.Model{Name: "local", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Messages) == 1 {
				call := reins.ToolCall{ID: "1", Name: "read", Arguments: json.RawMessage("{}")}
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{call}}, nil
			}
			if len(req.Messages) != 3 || req.Messages[2].Result.Content != data {
				return reins.Reply{}, fmt.Errorf("missing tool output")
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: "done"}, nil
		}}
		chat, err := openai.New(openai.Config{
			Model: "chat", APIKey: "fixture",
			HTTPClient: &http.Client{Transport: &localChat{toolBytes: int64(len(data))}},
		})
		if err != nil {
			b.Fatal(err)
		}
		for _, model := range []reins.Model{local, chat} {
			b.Run(fmt.Sprintf("%s/%dKiB", model.Name, size), func(b *testing.B) {
				agent, err := reins.New(model, read)
				if err != nil {
					b.Fatal(err)
				}
				opts := reins.RunOptions{MaxSteps: 2, Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
					if item.Kind == reins.FinalOutput {
						return trace.Content{State: trace.Complete, Text: item.Text}
					}
					return trace.Content{}
				}}
				want := trace.Content{State: trace.Complete, Text: "done"}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					r, err := agent.RunWith(context.Background(), "read", opts)
					if err != nil || r.Trace.StopReason != trace.Completed || len(r.Trace.Steps) != 2 ||
						r.Trace.Output != want || len(r.Messages) != 4 || r.Messages[2].Result == nil ||
						r.Messages[2].Result.Content != data || r.Trace.Steps[1].ModelCall.Input.State != trace.NotCaptured {
						b.Fatalf("invalid two-step run: %v", err)
					}
				}
			})
		}
	}
}

func BenchmarkSession(b *testing.B) {
	agent, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[0].Text}, nil
	}})
	if err != nil {
		b.Fatal(err)
	}
	for _, turns := range []int{50, 200} {
		b.Run(fmt.Sprint(turns), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s := agent.NewSession()
				for j := 0; j < turns; j++ {
					prompt := "next"
					if j == 0 {
						prompt = "first"
					}
					if r, err := s.Run(context.Background(), prompt); err != nil || r.Output != "first" {
						b.Fatalf("lost history: %v", err)
					}
				}
			}
		})
	}
}

func BenchmarkEval(b *testing.B) {
	in := eval.Input{Trace: trace.Run{Version: 1, Record: trace.Record{ID: "r"}}}
	for i := 0; i < 20; i++ {
		n := int64(10)
		in.Trace.Steps = append(in.Trace.Steps, trace.Step{
			Record: trace.Record{ID: fmt.Sprint(i)}, RunID: "r",
			ModelCall: trace.ModelCall{Attempts: []trace.Attempt{{InputTokens: &n, OutputTokens: &n}}},
			ToolCalls: []trace.ToolCall{{Name: "read"}},
		})
	}
	for _, count := range []int{1, 20} {
		var checks []eval.Check
		for i := 0; i < count; i++ {
			checks = append(checks, eval.Check{Name: fmt.Sprint(i), Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
				if len(in.Trace.Steps) != 20 {
					return eval.Verdict{}, fmt.Errorf("missing steps")
				}
				return eval.Verdict{Status: eval.Pass, Reason: "20 steps"}, nil
			}})
		}
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				r, err := eval.Evaluate(context.Background(), in, checks...)
				if err != nil || len(r.Results) != count {
					b.Fatalf("incomplete report: %v", err)
				}
			}
		})
	}
}
