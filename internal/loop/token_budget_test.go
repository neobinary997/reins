package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

func TestTokenBudgetHTTP(t *testing.T) {
	for _, tc := range []struct {
		name, second string
		final        bool
		want         trace.StopReason
		calls, tools int
	}{
		{"exact", "10", false, trace.TokenLimit, 2, 2},
		{"overshoot", "25", false, trace.TokenLimit, 2, 2},
		{"missing", "null", false, trace.UsageUnknown, 2, 2},
		{"answer at limit", "10", true, trace.Completed, 2, 1},
		{"answer above limit", "25", true, trace.Completed, 2, 1},
		{"one left", "9", false, trace.Completed, 3, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			var tools, prepared int
			var q reins.Steering
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n > 3 {
					http.Error(w, "unexpected request", 500)
					return
				}
				in, out := 50, "10"
				if n == 2 {
					in, out = 30, tc.second
				}
				if n == 3 {
					in, out = 1, "0"
				}
				body := fmt.Sprintf(`"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"id-%d","type":"function","function":{"name":"store","arguments":"{}"}}]}`, n)
				if n == 3 || n == 2 && tc.final {
					body = `"finish_reason":"stop","message":{"role":"assistant","content":"done"}`
				}
				fmt.Fprintf(w, `{"choices":[{%s}],"usage":{"prompt_tokens":%d,"completion_tokens":%s}}`, body, in, out)
			}))
			defer srv.Close()
			model, err := openai.New(openai.Config{Model: "local", BaseURL: srv.URL, APIKey: "test"})
			if err != nil {
				t.Fatal(err)
			}
			a, err := reins.New(model, reins.Tool{Definition: reins.ToolDefinition{Name: "store"}, Execute: func(context.Context, json.RawMessage) (string, error) {
				tools++
				if tools == 2 {
					q.Submit("pending")
				}
				return "stored", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			result, err := a.RunWith(context.Background(), "save", reins.RunOptions{MaxTokens: 100, Steering: &q,
				PrepareMessages: func(_ context.Context, r reins.Request) ([]reins.Message, error) { prepared++; return r.Messages, nil }})
			s := result.Trace.Summary()
			if err != nil || result.Trace.StopReason != tc.want || result.Trace.MaxTokens != 100 || int(calls.Load()) != tc.calls ||
				tools != tc.tools || prepared != tc.calls || s.Steps != tc.calls || s.Attempts != tc.calls || s.Usage != result.Usage {
				t.Fatalf("calls=%d tools=%d prepared=%d stop=%s summary=%+v err=%v", calls.Load(), tools, prepared, result.Trace.StopReason, s, err)
			}
			if tc.want == trace.Completed {
				if result.Output != "done" || len(q.Pending()) != 0 {
					t.Fatal("lost answer or steering")
				}
			} else if result.Trace.Status != trace.Stopped || result.Output != "" || len(q.Pending()) != 1 || result.Messages[len(result.Messages)-1].Result.Content != "stored" {
				t.Fatal("lost last batch or consumed steering")
			}
		})
	}
}

func TestTokenBudgetAttempts(t *testing.T) {
	count := func(n int64) *int64 { return &n }
	retry := reins.Attempt{Err: context.DeadlineExceeded, InputTokens: count(4), OutputTokens: count(1)}
	ok := reins.Attempt{InputTokens: count(5), OutputTokens: count(0)}
	for _, tc := range []struct {
		name     string
		limit    int64
		attempts []reins.Attempt
		want     trace.StopReason
	}{
		{"retry", 10, []reins.Attempt{retry, ok}, trace.TokenLimit},
		{"zero", 6, []reins.Attempt{ok}, trace.Completed},
		{"unreported", 10, nil, trace.UsageUnknown},
		{"negative", 10, []reins.Attempt{{InputTokens: count(-1), OutputTokens: count(1)}}, trace.UsageUnknown},
		{"missing success", 10, []reins.Attempt{retry}, trace.UsageUnknown},
		{"known subtotal", 5, []reins.Attempt{{InputTokens: count(5)}}, trace.TokenLimit},
		{"overflow", math.MaxInt64, []reins.Attempt{{InputTokens: count(math.MaxInt64 - 1), OutputTokens: count(2)}}, trace.TokenLimit},
		{"disabled", 0, nil, trace.Completed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			a, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
				calls++
				if calls > 1 {
					return reins.Reply{FinishReason: reins.FinishStop, Text: r.Messages[2].Result.ErrorKind}, nil
				}
				return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{ID: "1", Name: "unknown", Arguments: json.RawMessage("{}")}}, Attempts: tc.attempts}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if invalid, err := a.RunWith(ctx, "x", reins.RunOptions{MaxTokens: -1}); err == nil || invalid.Trace.ID != "" || calls != 0 {
				t.Fatal("negative budget started a run")
			}
			result, err := a.RunWith(ctx, "x", reins.RunOptions{MaxTokens: tc.limit})
			if err != nil || result.Trace.StopReason != tc.want || result.Trace.Summary().Attempts != len(tc.attempts) || (calls == 2) != (tc.want == trace.Completed) {
				t.Fatalf("calls=%d stop=%s usage=%+v err=%v", calls, result.Trace.StopReason, result.Usage, err)
			}
		})
	}
}

func TestTokenBudgetPrecedence(t *testing.T) {
	for _, stop := range []trace.StopReason{trace.ContextCanceled, trace.StepLimit, trace.CheckError, trace.ModelError} {
		t.Run(string(stop), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			n := int64(1)
			failure := errors.New("failed")
			a, err := reins.New(reins.Model{Name: "test", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				r := reins.Reply{Attempts: []reins.Attempt{{InputTokens: &n, OutputTokens: &n}}}
				if stop == trace.ModelError {
					r.Attempts[0].Err = failure
					return r, failure
				}
				r.FinishReason = reins.FinishToolCalls
				r.Calls = []reins.ToolCall{{ID: "t", Name: "ok", Arguments: json.RawMessage("{}")}}
				return r, nil
			}}, reins.Tool{Definition: reins.ToolDefinition{Name: "ok"}, Execute: func(context.Context, json.RawMessage) (string, error) { return "ok", nil }})
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{MaxTokens: 2}
			var want error
			switch stop {
			case trace.ContextCanceled:
				want = context.Canceled
				opts.Observe = func(_ context.Context, e reins.Event) {
					if e.Kind == reins.StepFinished {
						cancel()
					}
				}
			case trace.StepLimit:
				opts.MaxSteps = 1
			case trace.CheckError:
				want = failure
				opts.CheckTool = func(context.Context, reins.ToolCall) (bool, error) { return false, failure }
			case trace.ModelError:
				want = failure
			}
			r, err := a.RunWith(ctx, "test", opts)
			if !errors.Is(err, want) || r.Trace.StopReason != stop || r.Usage.InputTokens != 1 || r.Usage.OutputTokens != 1 || len(r.Trace.Steps) != 1 {
				t.Fatalf("stop=%s usage=%+v err=%v", r.Trace.StopReason, r.Usage, err)
			}
		})
	}
}

func TestTokenBudgetConcurrent(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	a, err := reins.New(reins.Model{Name: "local", Generate: func(_ context.Context, r reins.Request) (reins.Reply, error) {
		n := int64(1)
		reply := reins.Reply{Attempts: []reins.Attempt{{InputTokens: &n, OutputTokens: &n}}}
		if len(r.Messages) == 1 {
			entered <- struct{}{}
			<-release
			reply.FinishReason = reins.FinishToolCalls
			reply.Calls = []reins.ToolCall{{Name: "missing", ID: "1", Arguments: json.RawMessage("{}")}}
		} else {
			reply.FinishReason, reply.Text = reins.FinishStop, r.Messages[2].Result.ErrorKind
		}
		return reply, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan reins.Result, 2)
	for _, limit := range []int64{2, 4} {
		go func() {
			r, err := a.RunWith(context.Background(), "test", reins.RunOptions{MaxTokens: limit})
			if err != nil {
				t.Error(err)
			}
			done <- r
		}()
	}
	<-entered
	<-entered
	close(release)
	want := map[int64]trace.StopReason{2: trace.TokenLimit, 4: trace.Completed}
	for range 2 {
		r := <-done
		if want[r.Trace.MaxTokens] != r.Trace.StopReason || r.Usage.InputTokens*2 != r.Trace.MaxTokens {
			t.Fatalf("mixed usage: %+v", r)
		}
		delete(want, r.Trace.MaxTokens)
	}
}
