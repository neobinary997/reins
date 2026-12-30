package coding

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/trace"
)

func toolCall(id, name, args string) reins.Reply {
	return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
		{ID: id, Name: name, Arguments: json.RawMessage(args)},
	}}
}

func TestDockerRunTests(t *testing.T) {
	if os.Getenv("REINS_TEST_DOCKER") != "1" {
		t.Skip("requires the local Docker image")
	}
	t.Setenv("REINS_PRIVATE_PROBE", "host-only")
	w := &workspace{pkg: "counter", files: map[string]string{
		"go.mod":           "module example.org/probe\n\ngo 1.22\n",
		"counter/value.go": "package counter\nfunc Value() int { return undefinedValue }\n",
		"counter/value_test.go": `package counter
import ("os"; "testing")
func TestValue(t *testing.T) {
	if got := Value(); got != 2 { t.Errorf("got %d, want 2", got) }
}
func TestEnvironment(t *testing.T) {
	if os.Getuid() == 0 || os.Getenv("REINS_PRIVATE_PROBE") != "" { t.Fatal("unexpected user or environment") }
	if err := os.WriteFile("value.go", nil, 0644); err == nil { t.Fatal("writable source") }
	if _, err := os.Stat("/var/run/docker.sock"); !os.IsNotExist(err) { t.Fatal("Docker socket visible") }
}
`,
	}}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	model := reins.Model{Name: "scripted", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		r := req.Messages[len(req.Messages)-1].Result
		if r == nil {
			return toolCall("compile", "run_tests", "{}"), nil
		}
		switch r.CallID {
		case "compile":
			if r.ErrorKind != "tool_error" || !strings.Contains(r.Content, "undefinedValue") || !strings.HasPrefix(r.Content, "Build failed.") {
				t.Fatalf("missing compiler feedback: %+v", r)
			}
			return toolCall("build", "edit_file", `{"path":"counter/value.go","old_text":"undefinedValue","new_text":"1"}`), nil
		case "build":
			return toolCall("focused", "run_tests", `{"test":"TestValue"}`), nil
		case "focused":
			if r.ErrorKind != "tool_error" || !strings.Contains(r.Content, "got 1, want 2") {
				t.Fatalf("missing assertion: %+v", r)
			}
			return toolCall("repair", "edit_file", `{"path":"counter/value.go","old_text":"return 1","new_text":"return 2"}`), nil
		case "repair":
			return toolCall("full", "run_tests", "{}"), nil
		default:
			return reins.Reply{FinishReason: reins.FinishStop, Text: r.Content}, nil
		}
	}}
	agent, err := reins.New(model, w.tools("TestEnvironment", cancel)...)
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Run(ctx, "Fix counter.Value")
	if err != nil || result.Output != "Tests passed." || result.Trace.Summary().ToolsStarted != 5 {
		t.Fatalf("output=%q err=%v cause=%v", result.Output, err, context.Cause(ctx))
	}
}

func TestRunTestsArguments(t *testing.T) {
	fakeDocker(t, "exit 125")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	tools := sampleFiles().tools("TestPublic", cancel)
	if len(tools) != 5 || tools[4].Definition.Name != "run_tests" {
		t.Fatalf("unexpected tools: %v", tools)
	}
	for _, raw := range []string{`null`, `{"path":"../"}`, `{"test":null}`, `{"test":""}`, `{"test":"Test.*"}`,
		`{"test":"TestGood","test":"TestBad"}`, `{"test":"TestGood -v"}`, `{"test":"TestGood/sub"}`, `{"command":"go test"}`} {
		if msg, err := tools[4].Execute(ctx, json.RawMessage(raw)); err == nil || msg == "" || ctx.Err() != nil {
			t.Fatalf("unexpected execution for %s: %q, %v, %v", raw, msg, err, context.Cause(ctx))
		}
	}
}

func TestRunTestsMissingSelection(t *testing.T) {
	fakeDocker(t, `
case "$*" in *'-run ^TestMissing$ ./src') ;; *) exit 125 ;; esac
echo '{"Action":"start","Package":"local/src"}'
echo '{"Action":"pass","Package":"local/src"}'`)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	run := sampleFiles().tools("TestPublic", cancel)[4]
	msg, err := run.Execute(ctx, json.RawMessage(`{"test":"TestMissing"}`))
	if err == nil || !strings.Contains(msg, "TestMissing") || ctx.Err() != nil {
		t.Fatalf("an empty selection must be recoverable: %s, %v, %v", msg, err, context.Cause(ctx))
	}
}

func TestRunTestsSandboxFailure(t *testing.T) {
	for _, script := range []string{"echo private >&2; exit 125", "echo private; exit 1", "echo damaged"} {
		t.Run(script, func(t *testing.T) {
			fakeDocker(t, script)
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			calls := 0
			model := reins.Model{Name: "probe", Generate: func(context.Context, reins.Request) (reins.Reply, error) {
				calls++
				return toolCall("run", "run_tests", "{}"), nil
			}}
			agent, err := reins.New(model, sampleFiles().tools("TestPublic", cancel)...)
			if err != nil {
				t.Fatal(err)
			}
			res, err := agent.Run(ctx, "test")
			cause := context.Cause(ctx)
			if calls != 1 || res.Trace.StopReason != trace.ContextCanceled || !errors.Is(err, context.Canceled) ||
				cause == nil || errors.Is(cause, context.Canceled) || strings.Contains(cause.Error(), "private") {
				t.Fatalf("calls=%d reason=%s err=%v cause=%v", calls, res.Trace.StopReason, err, cause)
			}
		})
	}
}
