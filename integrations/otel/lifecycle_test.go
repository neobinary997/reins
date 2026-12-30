package otel_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	ot "go.opentelemetry.io/proto/otlp/trace/v1"
)

func TestLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name              string
		decision          reins.Decision
		cancelAt          reins.EventKind
		models, tools     int
		approval, failure string
	}{
		{"approve", reins.Approve, "", 2, 1, "approved", ""},
		{"reject", reins.Reject, "", 2, 0, "rejected", "rejected"},
		{"before tool", "", reins.ToolStarting, 1, 0, "", "not_executed"},
		{"during tool", "", "", 1, 1, "", "outcome_unknown"},
		{"before model", "", reins.ModelStarting, 0, 0, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			exportCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			requests := make(chan []*ot.Span, 2)
			exporter := receive(t, func(req *collector.ExportTraceServiceRequest) {
				select {
				case requests <- req.ResourceSpans[0].ScopeSpans[0].Spans:
				default:
					t.Error("extra export")
				}
			})
			var models, tools int
			model := reins.Model{Name: "script", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				models++
				tokens := int64(3)
				attempt := reins.Attempt{StartedAt: time.Now(), InputTokens: &tokens, OutputTokens: &tokens}
				reply := reins.Reply{FinishReason: reins.FinishStop, Text: "done"}
				if models == 1 {
					reply.Text = ""
					reply.FinishReason = reins.FinishToolCalls
					reply.Calls = []reins.ToolCall{{ID: "a", Name: "write", Arguments: json.RawMessage("{}")}}
				}
				attempt.EndedAt = time.Now()
				reply.Attempts = []reins.Attempt{attempt}
				return reply, nil
			}}
			tool := reins.Tool{Definition: reins.ToolDefinition{Name: "write"}, Execute: func(ctx context.Context, _ json.RawMessage) (string, error) {
				tools++
				if tc.failure == "outcome_unknown" {
					cancel()
					return "", ctx.Err()
				}
				return "ok", nil
			}}
			agent, err := reins.New(model, tool)
			if err != nil {
				t.Fatal(err)
			}
			opts := reins.RunOptions{Observe: func(_ context.Context, e reins.Event) {
				if e.Kind == tc.cancelAt {
					cancel()
				}
			}}
			if tc.decision != "" {
				opts.Checkpoints = reins.FileCheckpoints{Dir: t.TempDir()}
				opts.CheckTool = func(context.Context, reins.ToolCall) (bool, error) { return false, reins.ErrApprovalRequired }
			}
			result, err := agent.RunWith(ctx, "input", opts)
			reason := trace.ContextCanceled
			if tc.decision != "" {
				reason = trace.Completed
				if err != nil || result.Pause == nil || len(result.Trace.Steps) != 1 || result.Usage.InputTokens != 3 || result.Usage.OutputTokens != 3 {
					t.Fatalf("pause: %+v, %v", result, err)
				}
				if _, err := exporter.Export(exportCtx, result.Trace); !errors.Is(err, otel.ErrInput) || len(requests) != 0 || models != 1 || tools != 0 {
					t.Fatalf("paused export: %v, requests=%d models=%d tools=%d", err, len(requests), models, tools)
				}
				result, err = agent.Resume(ctx, result.Pause.ID, tc.decision, opts)
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation: %v", err)
			}
			if models != tc.models || tools != tc.tools {
				t.Fatalf("execution counts: models=%d tools=%d", models, tools)
			}
			receipt, err := exporter.Export(exportCtx, result.Trace)
			if err != nil || receipt.State != otel.Accepted || len(requests) != 1 || models != tc.models || tools != tc.tools {
				t.Fatalf("export: %+v %v, requests=%d models=%d tools=%d", receipt, err, len(requests), models, tools)
			}
			spans := <-requests
			var steps, calls, attempts, records int
			checkTool := func(attrs []*common.KeyValue, started bool) {
				records++
				if started != (tc.tools == 1) || lifecycleAttr(attrs, "reins.started").GetBoolValue() != started || lifecycleAttr(attrs, "reins.approval").GetStringValue() != tc.approval || lifecycleAttr(attrs, "error.type").GetStringValue() != tc.failure {
					t.Errorf("tool: %v", attrs)
				}
			}
			for _, s := range spans {
				switch s.Name {
				case "reins.run":
					if lifecycleAttr(s.Attributes, "reins.stop_reason").GetStringValue() != string(reason) || lifecycleAttr(s.Attributes, "reins.usage.input_subtotal").GetIntValue() != int64(3*tc.models) || lifecycleAttr(s.Attributes, "reins.usage.output_subtotal").GetIntValue() != int64(3*tc.models) {
						t.Errorf("run: %v", s)
					}
				case "reins.step":
					steps++
					for _, event := range s.Events {
						if event.Name == "reins.tool" {
							checkTool(event.Attributes, false)
							if event.TimeUnixNano != uint64(result.Trace.Steps[0].ToolCalls[0].RequestedAt.UnixNano()) {
								t.Errorf("request time: %v", event)
							}
						}
					}
				case "reins.model":
					calls++
					if lifecycleAttr(s.Attributes, "gen_ai.usage.input_tokens").GetIntValue() != 3 || lifecycleAttr(s.Attributes, "gen_ai.usage.output_tokens").GetIntValue() != 3 {
						t.Errorf("model usage: %v", s)
					}
				case "reins.attempt":
					attempts++
				case "reins.tool":
					checkTool(s.Attributes, true)
				}
			}
			if steps != max(1, tc.models) || calls != tc.models || attempts != tc.models || records != min(1, tc.models) || len(spans) != 1+steps+calls+attempts+tc.tools {
				t.Fatalf("unexpected spans: %v", spans)
			}
		})
	}
}

func lifecycleAttr(attrs []*common.KeyValue, key string) *common.AnyValue {
	for _, a := range attrs {
		if a.Key == key {
			return a.Value
		}
	}
	return nil
}
