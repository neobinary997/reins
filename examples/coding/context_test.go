package main

import (
	"context"
	"encoding/json"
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
	return omitReads(messages, len(messages), false, nil)
}

func successfulResult(r *reins.ToolResult) bool {
	return r != nil && r.Source == "tool" && r.ErrorKind == "" && r.InterruptedBy == ""
}

// write_file replaces only parser.go in this project. The latest write must
// still carry its full argument and its own positive acknowledgement.
func omitReplacedReads(messages []reins.Message) int {
	return replaceReads(messages, nil)
}

func replaceReads(messages []reins.Message, marker func(string) string) int {
	for i := len(messages) - 1; i >= 0; i-- {
		calls := messages[i].Calls
		for j := len(calls) - 1; j >= 0; j-- {
			c := calls[j]
			if c.Name != "write_file" {
				continue
			}
			var args map[string]string
			if json.Unmarshal(c.Arguments, &args) != nil || len(args) != 1 ||
				args["content"] == "" || args["content"] == "[omitted]" {
				return 0
			}
			for k := i + 1; k < len(messages) && messages[k].Role == reins.RoleTool; k++ {
				r := messages[k].Result
				if successfulResult(r) && r.CallID == c.ID && r.Content == "Updated parser.go" {
					return omitReads(messages, k, true, marker)
				}
			}
			return 0
		}
	}
	return 0
}

func omitReads(messages []reins.Message, before int, parserOnly bool, marker func(string) string) int {
	last := -1
	for i, m := range messages {
		if len(m.Calls) > 0 {
			last = i
		}
	}
	var calls []reins.ToolCall
	omitted := 0
	for i, m := range messages {
		if i >= last || i >= before {
			break
		}
		if len(m.Calls) > 0 {
			calls = m.Calls
		}
		r := m.Result
		if !successfulResult(r) || len(r.Content) <= 1024 {
			continue
		}
		for _, c := range calls {
			if c.ID == r.CallID && c.Name == "read_file" {
				if parserOnly {
					var args map[string]string
					if json.Unmarshal(c.Arguments, &args) != nil || len(args) != 1 || args["path"] != "parser.go" {
						break
					}
				}
				if marker != nil {
					r.Content = marker(r.Content)
				} else {
					r.Content = "[omitted]"
				}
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

const revisionTask = "Report the CSV examples from the // Example: comments in parser.go before and after the rewrite. Return only the two exact CSV records in chronological order, one per line, without the comment prefix or markdown. If a record is unavailable use UNKNOWN for that line."
const revisionAnswer = `client-731,"Lan, Jun"
client-409,"Lo, Ari"`

// Seed both follow-ups with actual tool results from the isolated project.
// The measured run can read the current files but cannot undo the rewrite.
func lookupRun(ctx context.Context, p project, m reins.Model, task eval.Case, prepareMessages func(context.Context, reins.Request) ([]reins.Message, error), extra ...reins.Tool) (trace.Run, error) {
	return lookupConfigured(ctx, p, m, task, func(opts *reins.RunOptions) {
		opts.PrepareMessages = prepareMessages
	}, extra...)
}

func lookupConfigured(ctx context.Context, p project, m reins.Model, task eval.Case, configure func(*reins.RunOptions), extra ...reins.Tool) (trace.Run, error) {
	tools := make(map[string]reins.Tool)
	for _, tool := range p.tools(nil) {
		tools[tool.Definition.Name] = tool
	}
	agent, err := reins.New(m, append([]reins.Tool{tools["read_file"]}, extra...)...)
	if err != nil {
		return trace.Run{}, err
	}
	history := []reins.Message{{Role: reins.RoleUser, Text: "Read parser.go and parser_test.go for my next question."}}
	seed := func(id, name, key, value string) error {
		args, _ := json.Marshal(map[string]string{key: value})
		body, err := tools[name].Execute(ctx, args)
		if err != nil {
			return err
		}
		history = append(history,
			reins.Message{Role: reins.RoleAssistant, Calls: []reins.ToolCall{{ID: id, Name: name, Arguments: args}}},
			reins.Message{Role: reins.RoleTool, Result: &reins.ToolResult{CallID: id, Source: "tool", Content: body}})
		return nil
	}
	if err := seed("call_1", "read_file", "path", "parser.go"); err != nil {
		return trace.Run{}, err
	}
	done := "I've read both files."
	if task.ID == "revision" {
		history[0].Text = "Read parser.go, fix the CSV parser and update the example."
		fixed, err := fixture.ReadFile("testdata/fixed.go")
		if err != nil {
			return trace.Run{}, err
		}
		if err := seed("call_2", "write_file", "content", string(fixed)+`// Example: client-409,"Lo, Ari"`+"\n"); err != nil {
			return trace.Run{}, err
		}
		done = "I've updated parser.go."
	} else if err := seed("call_2", "read_file", "path", "parser_test.go"); err != nil {
		return trace.Run{}, err
	}
	history = append(history, reins.Message{Role: reins.RoleAssistant, Text: done})
	opts := reins.RunOptions{
		History: history, MaxSteps: 3,
		Capture: func(_ context.Context, item reins.CaptureItem) trace.Content {
			if item.Kind == reins.FinalOutput {
				return trace.Content{State: trace.Complete, Text: item.Text}
			}
			return trace.Content{}
		},
	}
	configure(&opts)
	result, err := agent.RunWith(ctx, task.Input, opts)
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

func scriptedRevision(_ context.Context, req reins.Request) (reins.Reply, error) {
	return revisionReply(req.Messages[2].Result.Content, req.Messages[3].Calls[0].Arguments, req.Messages[len(req.Messages)-1].Result)
}

// Other scenarios can supply the same evidence even when the read and
// write are separated by additional tool batches.
func revisionReply(original string, write json.RawMessage, last *reins.ToolResult) (reins.Reply, error) {
	example := func(src string) string {
		if _, text, ok := strings.Cut(src, "// Example: "); ok {
			line, _, _ := strings.Cut(text, "\n")
			return line
		}
		return "UNKNOWN"
	}
	var args map[string]string
	if err := json.Unmarshal(write, &args); err != nil {
		return reins.Reply{}, err
	}
	if _, hint, ok := strings.Cut(original, "read_snapshot"); ok {
		if last == nil {
			arguments := json.RawMessage(strings.Trim(hint, "()"))
			if text, partial := strings.CutPrefix(hint, " using ref "); partial {
				ref, _, _ := strings.Cut(text, " ")
				arguments, _ = json.Marshal(map[string]string{"ref": ref, "keyword": "// Example:"})
			}
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{{
				ID: "restore", Name: "read_snapshot", Arguments: arguments,
			}}}, nil
		}
		original = last.Content
	}
	before := example(original)
	after := example(args["content"])
	return reins.Reply{FinishReason: reins.FinishStop, Text: before + "\n" + after}, nil
}

var contextVariants = []string{"full", "compact", "replaced", "recoverable", "conditional", "partial"}

func TestContextCompression(t *testing.T) {
	compareContext(t, nil, 0)
}

// Each order runs eighteen fresh samples with at most 6*(8+3+3) requests.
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
	for i, first := range contextVariants {
		if !t.Run(first+"-first", func(t *testing.T) { compareContext(t, &m, i) }) {
			break
		}
	}
}

func contextCompletion() eval.Check {
	return eval.Check{Name: "completed", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		status := eval.InsufficientEvidence
		switch in.Trace.StopReason {
		case trace.Completed:
			status = eval.Pass
		case trace.StepLimit:
			status = eval.Fail
		}
		return eval.Verdict{Status: status, Reason: "stop reason: " + string(in.Trace.StopReason)}, nil
	}}
}

func revisionCase() batch.Case {
	return batch.Case{
		Task:     eval.Case{ID: "revision", Input: revisionTask},
		Checks:   []eval.Check{eval.OutputEquals(revisionAnswer), contextCompletion()},
		Required: []string{"completed", "output_equals"},
	}
}

func contextSuite(live *reins.Model) batch.Suite {
	completed := contextCompletion()
	suite := batch.Suite{Revision: "context-v5-scripted", Cases: []batch.Case{
		{Task: eval.Case{ID: "csv", Input: task}, Checks: append(csvChecks(), completed), Required: []string{"completed", "TestCSV", "TestCompatibility"}},
		{Task: eval.Case{ID: "lookup", Input: lookupTask}, Checks: []eval.Check{eval.OutputEquals(lookupAnswer), completed}, Required: []string{"completed", "output_equals"}},
		revisionCase(),
	}}
	if live != nil {
		suite.Revision = "context-v5-docker-" + live.Name
	}
	return suite
}

const oldExample = `// Example: client-731,"Lan, Jun"` + "\n"

func seedContextFile(p project, id string) (int, error) {
	src, err := fixture.ReadFile("testdata/project/parser.go")
	if err != nil {
		return 0, err
	}
	if id == "revision" {
		src = append(src, oldExample...)
	}
	src = append(src, "//"+strings.Repeat("x", 8189)+"\n"...)
	return len(src), os.WriteFile(filepath.Join(p.dir, "parser.go"), src, 0644)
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
		sourceSize, err := seedContextFile(p, s.Task.ID)
		if err != nil {
			return env, err
		}
		m := scripted("fixed.go")
		switch s.Task.ID {
		case "lookup":
			m = reins.Model{Name: "scripted-lookup", Generate: scriptedLookup}
		case "revision":
			m = reins.Model{Name: "scripted-revision", Generate: scriptedRevision}
		case "csv":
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
		snapshots := readSnapshots{conditional: s.Variant == "conditional", partial: s.Variant == "partial"}
		withSnapshots := s.Variant == "recoverable" || snapshots.conditional || snapshots.partial
		var extra []reins.Tool
		if withSnapshots {
			extra = []reins.Tool{snapshots.tool()}
		}
		generate := m.Generate
		var sizes, edits []int
		m.Generate = func(ctx context.Context, req reins.Request) (reins.Reply, error) {
			n := 0
			switch s.Variant {
			case "compact":
				n = omitOldReads(req.Messages)
			case "replaced":
				n = omitReplacedReads(req.Messages)
			case "recoverable", "conditional", "partial":
				n = snapshots.compress(req.Messages)
				// Keep requests identical to full until a snapshot exists.
				isSnapshot := func(tool reins.ToolDefinition) bool { return tool.Name == "read_snapshot" }
				if len(snapshots.byRef) == 0 {
					req.Tools = slices.DeleteFunc(req.Tools, isSnapshot)
				}
				if live == nil && slices.ContainsFunc(req.Tools, isSnapshot) != (n > 0) {
					t.Errorf("%s: snapshot tool visibility disagrees with archived reads", s.Task.ID)
				}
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
			if s.Task.ID != "csv" {
				r, err = lookupRun(ctx, p, m, s.Task, nil, extra...)
			} else {
				r, err = runCSV(ctx, p, m, s.Task.Input, extra...)
			}
			t.Logf("%s %s run=%s bytes=%v omitted=%v snapshots=%d restored=%d restored_bytes=%d keyword_hits=%d range_hits=%d keyword_misses=%d",
				s.Variant, s.Task.ID, r.ID, sizes, edits, len(snapshots.byRef), snapshots.restored, snapshots.bytes,
				snapshots.keywords, snapshots.ranges, snapshots.misses)
			// A failed preflight or model request must not start a paid follow-up.
			if err != nil && live != nil {
				stop(err)
			}
			if live == nil {
				var want []int
				switch s.Task.ID {
				case "csv":
					want = []int{0, 0, 1, 1}
				case "lookup":
					want = []int{0}
					if s.Variant == "compact" {
						want = []int{1, 1}
					}
				case "revision":
					want = []int{1}
					if withSnapshots {
						want = []int{1, 1}
						wantBytes := sourceSize
						if snapshots.partial {
							wantBytes = len(oldExample)
						}
						if snapshots.restored != 1 || snapshots.bytes != wantBytes {
							t.Errorf("%s: expected one retrieval of %d bytes, got %d for %d bytes", s.Variant, wantBytes, snapshots.restored, snapshots.bytes)
						}
					}
				}
				if s.Variant == "full" {
					clear(want)
				}
				if !slices.Equal(edits, want) {
					t.Errorf("%s %s omissions=%v, want %v", s.Variant, s.Task.ID, edits, want)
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
				if tool.Name == "read_snapshot" {
					names = append(names, tool.Name)
				} else {
					names = append(names, displayTool(tool.Name))
				}
			}
			for _, a := range step.ModelCall.Attempts {
				if a.InputTokens != nil && a.OutputTokens != nil {
					t.Logf("step=%d input=%d output=%d tools=%v", step.Number, *a.InputTokens, *a.OutputTokens, names)
				}
			}
		}
	}
}

func compareContext(t *testing.T, live *reins.Model, first int) {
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
	results := make(map[string]batch.Result)
	for i := range contextVariants {
		variant := contextVariants[(first+i)%len(contextVariants)]
		results[variant] = run(variant)
	}
	for i, a := range contextVariants {
		for _, b := range contextVariants[i+1:] {
			diff, err := batch.Compare(results[a], results[b])
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s vs %s paired=%+v", a, b, diff.Totals)
			for _, c := range diff.Cases {
				inputs := c.Metrics.InputTokens
				if inputs.Pairs > 0 {
					t.Logf("%s input_tokens %s=%.0f %s=%.0f delta=%+.0f", c.CaseID, a, *inputs.BaselineMean, b, *inputs.CandidateMean, *inputs.Delta)
				}
			}
		}
	}
	if live != nil {
		return
	}
	for variant, result := range results {
		for _, s := range result.Samples {
			want := eval.CasePassed
			if s.CaseID == "revision" && (variant == "compact" || variant == "replaced") {
				want = eval.CaseFailed
			}
			if s.Outcome != want || s.StopReason != trace.Completed {
				t.Errorf("%s %s: stop=%s outcome=%s, want completed %s", variant, s.CaseID, s.StopReason, s.Outcome, want)
			}
			if s.CaseID == "lookup" {
				reads := 0
				if variant == "compact" {
					reads = 1
				}
				if got := s.Report.Summary.ToolsStarted; got != reads {
					t.Errorf("%s lookup: %d rereads, want %d", variant, got, reads)
				}
			}
		}
	}
}
