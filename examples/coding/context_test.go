package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

// The loop gives Generate an isolated snapshot. Keep the latest tool batch
// intact and match IDs only within the assistant message that issued them.
func omitOldReads(messages []reins.Message) int {
	last := -1
	for i, m := range messages {
		if len(m.Calls) > 0 {
			last = i
		}
	}
	var calls []reins.ToolCall
	omitted := 0
	for i, m := range messages {
		if i >= last {
			break
		}
		if len(m.Calls) > 0 {
			calls = m.Calls
		}
		r := m.Result
		if r == nil || r.Source != "tool" || r.ErrorKind != "" || r.InterruptedBy != "" || len(r.Content) <= 1024 {
			continue
		}
		for _, c := range calls {
			if c.ID == r.CallID && c.Name == "read_file" {
				r.Content = "[omitted]"
				omitted++
				break
			}
		}
	}
	return omitted
}

func TestOmitOldReads(t *testing.T) {
	large := strings.Repeat("x", 1025)
	calls := []reins.ToolCall{
		{ID: "limit", Name: "read_file"}, {ID: "old", Name: "read_file"},
		{ID: "failed", Name: "read_file"}, {ID: "write", Name: "write_file"},
		{ID: "unknown", Name: "read_file"},
	}
	msgs := []reins.Message{{Role: reins.RoleAssistant, Calls: calls}}
	// Reuse IDs with different tools across batches. The entire last batch stays.
	for _, r := range []*reins.ToolResult{
		{CallID: "limit", Source: "tool", Content: large[:1024]},
		{CallID: "old", Source: "tool", Content: large},
		{CallID: "failed", Source: "tool", ErrorKind: "tool_error", Content: large},
		{CallID: "write", Source: "tool", Content: large},
		{CallID: "unknown", Source: "loop", ErrorKind: "outcome_unknown", InterruptedBy: trace.ContextCanceled, Content: large},
	} {
		msgs = append(msgs, reins.Message{Role: reins.RoleTool, Result: r})
	}
	msgs = append(msgs,
		reins.Message{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: "old", Name: "search"}, {ID: "write", Name: "read_file"}}},
		reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "old", Source: "tool", Content: large}},
		reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: "write", Source: "tool", Content: large}})
	if n := omitOldReads(msgs); n != 1 {
		t.Fatalf("omitted %d results, want 1", n)
	}
	for i, want := range map[int]string{1: large[:1024], 2: "[omitted]", 3: large, 4: large, 5: large, 7: large, 8: large} {
		if r := msgs[i].Result; r == nil || r.Content != want {
			t.Errorf("unexpected content at message %d", i)
		}
	}
}

const lookupTask = "Give the exact Go doc comment for ParseLine (omit the // prefix), then a newline and the public test function name without parentheses. No Markdown or other text. You may reread files if needed."
const lookupAnswer = "ParseLine parses one CSV record. An empty line returns a non-nil empty slice and no error.\nTestCSV"

// Both variants resume the same two completed file reads. Only the follow-up
// counts towards the measured run. No write or execution tools are available.
func lookupRun(ctx context.Context, p project, m reins.Model, input string) (trace.Run, error) {
	var read reins.Tool
	for _, tool := range p.tools(nil) {
		if tool.Definition.Name == "read_file" {
			read = tool
		}
	}
	agent, err := reins.New(m, read)
	if err != nil {
		return trace.Run{}, err
	}
	history := []reins.Message{{Role: reins.RoleUser, Text: "Read parser.go and parser_test.go for my next question."}}
	for i, path := range []string{"parser.go", "parser_test.go"} {
		args, _ := json.Marshal(map[string]string{"path": path})
		id := fmt.Sprintf("call_%d", i+1)
		body, err := read.Execute(ctx, args)
		if err != nil {
			return trace.Run{}, err
		}
		history = append(history,
			reins.Message{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: id, Name: "read_file", Arguments: args}}},
			reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: id, Source: "tool", Content: body}})
	}
	history = append(history, reins.Message{Role: reins.RoleAssistant, Text: "I've read both files."})
	result, err := agent.RunWith(ctx, input, reins.RunOptions{
		History: history, MaxSteps: 3,
		Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
			if item.Kind == reins.FinalOutput {
				return trace.Content{State: trace.Complete, Text: item.Text}
			}
			return trace.Content{}
		},
	})
	return result.Trace, err
}

func scriptedLookup(_ context.Context, req reins.Request) (reins.Reply, error) {
	var doc, name string
	for _, msg := range req.Messages {
		if msg.Result == nil || msg.Result.ErrorKind != "" {
			continue
		}
		for _, line := range strings.Split(msg.Result.Content, "\n") {
			if strings.HasPrefix(line, "// ParseLine ") {
				doc = strings.TrimPrefix(line, "// ")
			}
			if strings.HasPrefix(line, "func Test") {
				name, _, _ = strings.Cut(strings.TrimPrefix(line, "func "), "(")
			}
		}
	}
	if doc == "" {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{
			ID: "again", Name: "read_file", Arguments: json.RawMessage(`{"path":"parser.go"}`),
		}}}, nil
	}
	return reins.Reply{FinishReason: reins.FinishStop, Text: doc + "\n" + name}, nil
}

func TestContextCompression(t *testing.T) {
	compareContext(t, nil, false)
}

// Explicit opt-in only. Each order runs four fresh samples with at most
// 2*(8+3) non-retried requests. Never pass the API key to the Docker CLI.
func TestLiveContextCompression(t *testing.T) {
	if os.Getenv("REINS_TEST_CONTEXT_LIVE") != "1" {
		t.Skip("requires explicit opt-in, Docker and model credentials")
	}
	cfg := openai.Config{BaseURL: os.Getenv("DASHSCOPE_BASE_URL"), Model: os.Getenv("DASHSCOPE_MODEL"), APIKey: os.Getenv("DASHSCOPE_API_KEY")}
	t.Setenv("DASHSCOPE_API_KEY", "")
	if cfg.BaseURL == "" {
		t.Fatal("set DASHSCOPE_BASE_URL to the intended endpoint")
	}
	m, err := openai.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("model=%s", m.Name)
	if t.Run("full-first", func(t *testing.T) { compareContext(t, &m, false) }) {
		t.Run("compact-first", func(t *testing.T) { compareContext(t, &m, true) })
	}
}

func contextSuite(live *reins.Model) batch.Suite {
	completed := eval.Check{Name: "completed", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		status := eval.InsufficientEvidence
		switch in.Trace.StopReason {
		case trace.Completed:
			status = eval.Pass
		case trace.StepLimit:
			status = eval.Fail
		}
		return eval.Verdict{Status: status, Reason: "stop reason: " + string(in.Trace.StopReason)}, nil
	}}
	suite := batch.Suite{Revision: "context-v1-scripted", Cases: []batch.Case{
		{Task: eval.Case{ID: "csv", Input: task}, Checks: append(csvChecks(), completed), Required: []string{"completed", "TestCSV", "TestCompatibility"}},
		{Task: eval.Case{ID: "lookup", Input: lookupTask}, Checks: []eval.Check{eval.OutputEquals(lookupAnswer), completed}, Required: []string{"completed", "output_equals"}},
	}}
	if live != nil {
		suite.Revision = "context-v1-docker-" + live.Name
	}
	return suite
}

func prepareContext(t *testing.T, live *reins.Model, stop context.CancelCauseFunc) batch.Prepare {
	return func(ctx context.Context, s batch.Sample) (batch.Environment, error) {
		root, err := os.MkdirTemp("", "reins-context-")
		if err != nil {
			return batch.Environment{}, err
		}
		env := batch.Environment{Close: func(context.Context) error { return os.RemoveAll(root) }}
		p, err := prepare(root, live != nil)
		if err != nil {
			return env, err
		}
		src, err := fixture.ReadFile("testdata/project/parser.go")
		if err != nil {
			return env, err
		}
		padding := "//" + strings.Repeat("x", 8189) + "\n"
		if err := os.WriteFile(filepath.Join(p.dir, "parser.go"), append(src, padding...), 0644); err != nil {
			return env, err
		}
		m := scripted("fixed.go")
		if s.Task.ID == "lookup" {
			m = reins.Model{Name: "scripted-lookup", Generate: scriptedLookup}
		} else {
			env.Collect = func(ctx context.Context, id string) ([]eval.Evidence, error) { return collectCSV(ctx, p, id) }
			if live != nil {
				if dir, err := os.UserCacheDir(); err == nil {
					p.warmCache(ctx, filepath.Join(dir, "reins", "coding"))
				}
			}
		}
		if live != nil {
			m = *live
		}
		generate := m.Generate
		var sizes, edits []int
		m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
			n := 0
			if s.Variant == "compact" {
				n = omitOldReads(req.Messages)
			}
			data, err := json.Marshal(req)
			if err != nil {
				return reins.Reply{}, err
			}
			sizes, edits = append(sizes, len(data)), append(edits, n)
			return generate(ctx, req)
		}
		env.Run = func(ctx context.Context) (trace.Run, error) {
			var r trace.Run
			var err error
			if s.Task.ID == "lookup" {
				r, err = lookupRun(ctx, p, m, s.Task.Input)
			} else {
				r, err = runCSV(ctx, p, m, s.Task.Input)
			}
			t.Logf("%s %s run=%s bytes=%v omitted=%v", s.Variant, s.Task.ID, r.ID, sizes, edits)
			// A failed preflight or model request must not start a paid follow-up.
			if err != nil && live != nil {
				stop(err)
			}
			if live == nil && s.Variant == "compact" {
				want := []int{0, 0, 1, 1}
				if s.Task.ID == "lookup" {
					want = []int{1, 1}
				}
				if !slices.Equal(edits, want) {
					t.Errorf("%s omissions=%v, want %v", s.Task.ID, edits, want)
				}
			}
			return r, err
		}
		return env, nil
	}
}

func logContextSamples(t *testing.T, r batch.Result) {
	t.Helper()
	for _, s := range r.Samples {
		if s.Status != batch.Completed || s.Report == nil {
			t.Fatalf("%s %s status=%s errors=%v", r.Variant, s.CaseID, s.Status, s.Errors)
		}
		for _, failure := range s.Report.Errors {
			t.Errorf("%s %s check error: %s", r.Variant, s.CaseID, failure.Name)
		}
		v := s.Report.Summary
		t.Logf("%s %s outcome=%s checks=%v steps=%d attempts=%d tools=%d usage=%+v duration=%s", r.Variant, s.CaseID, s.Outcome, statuses(*s.Report), v.Steps, v.Attempts, v.ToolsStarted, v.Usage, v.Duration)
		for _, step := range s.Input.Trace.Steps {
			var names []string
			for _, tool := range step.ToolCalls {
				names = append(names, displayTool(tool.Name))
			}
			for _, a := range step.ModelCall.Attempts {
				if a.InputTokens != nil && a.OutputTokens != nil {
					t.Logf("step=%d input=%d output=%d tools=%v", step.Number, *a.InputTokens, *a.OutputTokens, names)
				}
			}
		}
	}
}

func compareContext(t *testing.T, live *reins.Model, reverse bool) {
	t.Helper()
	deadline, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	ctx, stop := context.WithCancelCause(deadline)
	defer stop(nil)
	suite := contextSuite(live)
	prepareSample := prepareContext(t, live, stop)
	run := func(variant string) batch.Result {
		t.Helper()
		opts := batch.Options{ID: t.Name() + "/" + variant, Variant: variant, Timeout: 3 * time.Minute}
		r, err := batch.Run(ctx, suite, opts, prepareSample)
		if cause := context.Cause(ctx); cause != nil {
			t.Fatal(cause)
		}
		if err != nil {
			t.Fatal(err)
		}
		logContextSamples(t, r)
		return r
	}
	var base, candidate batch.Result
	if reverse {
		candidate, base = run("compact"), run("full")
	} else {
		base, candidate = run("full"), run("compact")
	}
	diff, err := batch.Compare(base, candidate)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("paired=%+v", diff.Totals)
	for _, c := range diff.Cases {
		inputs := c.Metrics.InputTokens
		if inputs.Pairs > 0 {
			t.Logf("%s input_tokens full=%.0f compact=%.0f delta=%+.0f", c.CaseID, *inputs.BaselineMean, *inputs.CandidateMean, *inputs.Delta)
		}
	}
	if live == nil && (diff.Totals.BothPassed != 2 || base.Samples[1].Report.Summary.ToolsStarted != 0 || candidate.Samples[1].Report.Summary.ToolsStarted != 1) {
		t.Fatal("expected both tasks to pass with one extra file read for compact lookup")
	}
}
