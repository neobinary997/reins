package coding

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
)

func TestSearchConfig(t *testing.T) {
	var base, candidate experimentConfig
	if err := readJSON("configs/deepseek.json", &base); err != nil {
		t.Fatal(err)
	}
	if err := readJSON("configs/deepseek-search.json", &candidate); err != nil {
		t.Fatal(err)
	}
	base.ReadStrategy = "search-v1"
	if base != candidate {
		t.Fatal("expected only the read strategy to change")
	}
	for _, field := range []string{
		`"readStrategy":"unknown"`, `"readStrategy":""`, `"readStrategy":null`,
		`"readStrategy":"search-v1","readStrategy":"search-v1"`,
	} {
		var cfg experimentConfig
		if err := json.Unmarshal([]byte("{"+field+","+liveTestConfig[1:]), &cfg); err == nil {
			if _, err := cfg.options(); err == nil {
				t.Errorf("accepted %s", field)
			}
		}
	}
	base.Model, base.Scripted = "", "reference"
	if _, err := base.options(); err == nil {
		t.Fatal("accepted a read strategy for a fixed script")
	}
}

// Count complete HTTP bodies, including tool schemas, repeated history and
// extra decisions. The stub's fixed usage only exercises budget accounting.
func TestSearchInput(t *testing.T) {
	for _, n := range []int{0, 400} {
		t.Run(fmt.Sprintf("padding-%d", n), func(t *testing.T) {
			repo := batchFixture(t, "probe").repo

			src := "package eval\n" + strings.Repeat("// unrelated implementation\n", n) + searchTarget
			if err := os.WriteFile(filepath.Join(repo, "source.tar"), fixtureSource(t, tar.Header{}, src), 0600); err != nil {
				t.Fatal(err)
			}
			if err := writeNewFile(filepath.Join(repo, "expected.go"), strings.Replace(src, "41", "42", 1)); err != nil {
				t.Fatal(err)
			}
			base := runSearchFixture(t, repo, len(src), "control", liveTestConfig, codingPrompt)
			search := runSearchFixture(t, repo, len(src), "search", `{"readStrategy":"search-v1",`+liveTestConfig[1:], searchPrompt)
			t.Logf("HTTP bytes and requests: control=%+v search=%+v", base, search)
			if base.calls != 4 || search.calls != 5 || search.output <= base.output ||
				(n == 0 && search.input <= base.input) || (n > 0 && search.input+search.output >= base.input+base.output) {
				t.Fatal("unexpected end-to-end cost of an extra search")
			}
			var out bytes.Buffer
			if err := RunCLI(context.Background(), "", []string{"compare", filepath.Join(repo, "control.json"), filepath.Join(repo, "search.json")}, &out); err != nil ||
				!strings.Contains(out.String(), "change=both_passed model_calls=4->5 attempts=4->5 input_tokens=16->20 output_tokens=4->5 read_calls=1->1 rereads=0->0 exact_rereads=0->0") {
				t.Fatalf("compare: %s %v", out.String(), err)
			}
		})
	}
}

const searchTarget = "func Value() int {\n\treturn 41\n}\n"

type searchTraffic struct{ input, output, calls int64 }

func runSearchFixture(t *testing.T, repo string, size int, name, config, system string) searchTraffic {
	t.Helper()
	var input, output, calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role, Content string
				ID            string `json:"tool_call_id"`
			}
		}
		if err != nil || json.Unmarshal(raw, &req) != nil || len(req.Messages) < 2 || req.Messages[0].Content != system {
			t.Error("unexpected system prompt or request")
			http.Error(w, "bad request", 400)
			return
		}
		input.Add(int64(len(raw)))
		calls.Add(1)
		call := func(id, tool, args string) string {
			return fmt.Sprintf(`{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}}`, id, tool, args)
		}
		last := req.Messages[len(req.Messages)-1]
		var choice string
		switch {
		case last.Role == "user":
			if strings.Contains(req.Messages[0].Content, "use search with a specific symbol") {
				choice = call("find", "search", `{"query":"func Value("}`)
			} else {
				choice = call("read", "read_file", `{"path":"eval/check.go"}`)
			}
		case last.ID == "find":
			var line int
			if _, err := fmt.Sscanf(last.Content, "eval/check.go:%d:func Value() int {", &line); err != nil {
				t.Errorf("search: %s", last.Content)
			}
			choice = call("read", "read_file", fmt.Sprintf(`{"path":"eval/check.go","start_line":%d,"end_line":%d}`, line, line+2))
		case last.ID == "read" && strings.Contains(last.Content, searchTarget):
			choice = call("edit", "edit_file", `{"path":"eval/check.go","old_text":"return 41","new_text":"return 42"}`)
		case last.ID == "edit" && last.Content == "Updated eval/check.go":
			choice = call("tests", "run_tests", "{}")
		case last.ID == "tests":
			choice = `{"finish_reason":"stop","message":{"role":"assistant","content":"Updated Value and ran tests."}}`
		default:
			t.Errorf("unexpected tool response for %q", last.ID)
			http.Error(w, "unexpected tool result", 400)
			return
		}
		body := `{"choices":[` + choice + `],"usage":{"prompt_tokens":4,"completion_tokens":1}}`
		output.Add(int64(len(body)))
		io.WriteString(w, body)
	}))
	defer server.Close()
	t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
	t.Setenv("DASHSCOPE_BASE_URL", server.URL)
	cfg, path := filepath.Join(repo, name+"-config.json"), filepath.Join(repo, name+".json")
	if err := writeNewFile(cfg, config); err != nil {
		t.Fatal(err)
	}
	args := []string{"run", "-live", "-max-tokens", "100", "-config", cfg, "-out", path}
	if err := runCLI(context.Background(), repo, args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	var a experimentArchive
	result, err := a.load(path)
	if err != nil || len(result.Samples) != 1 || result.Samples[0].Outcome != eval.CasePassed {
		t.Fatalf("unexpected result: %+v %v", result.Samples, err)
	}
	s := result.Samples[0]
	d := a.Diagnostics[s.RunID]
	want, variant := size, "bailian-fake-model-coding-v1"
	if system == searchPrompt {
		want, variant = len(searchTarget), variant+"-search-v1"
	}
	if result.Variant != variant || d.ReadBytes != int64(want) || d.Reads == nil || *d.Reads != (readCounts{Calls: 1}) || d.FirstPublicPassStep == 0 || int64(s.Report.Summary.Attempts) != calls.Load() {
		t.Fatalf("variant=%s diagnostics=%+v calls=%d", result.Variant, d, calls.Load())
	}
	return searchTraffic{input.Load(), output.Load(), calls.Load()}
}

func TestSearchOldVersion(t *testing.T) {
	w := sampleFiles()
	w.files["src/a.go"] = "package src\n// example: alpha-731\n"
	const read = `{"path":"src/a.go","start_line":2,"end_line":2}`
	const followup = "What were the examples before and after the edit?"
	m := reins.Model{Name: "lookup", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Text == followup {
			var answers []string
			for _, msg := range req.Messages {
				if r := msg.Result; r != nil && strings.HasPrefix(r.Content, "// example: ") {
					answers = append(answers, strings.TrimSpace(strings.TrimPrefix(r.Content, "// example: ")))
				}
			}
			return reins.Reply{FinishReason: reins.FinishStop, Text: strings.Join(answers, " / ")}, nil
		}
		if last.Result == nil {
			return toolCall("before", "read_file", read), nil
		}
		switch last.Result.CallID {
		case "before":
			return toolCall("change", "edit_file", `{"path":"src/a.go","old_text":"alpha","new_text":"beta"}`), nil
		case "change":
			return toolCall("after", "read_file", read), nil
		default:
			return reins.Reply{FinishReason: reins.FinishStop, Text: "Updated."}, nil
		}
	}}
	a, err := reins.New(m, w.fileTools()...)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := a.RunWith(ctx, "Update the example.", reins.RunOptions{System: searchPrompt, MaxSteps: 4})
	if err != nil {
		t.Fatal(err)
	}
	ask := func() string {
		t.Helper()
		result, err := a.RunWith(ctx, followup, reins.RunOptions{History: first.Messages, System: searchPrompt, MaxSteps: 1})
		if err != nil {
			t.Fatal(err)
		}
		return result.Output
	}
	if got := ask(); got != "alpha-731 / beta-731" || *w.progress.snapshot().Reads != (readCounts{Calls: 2}) {
		t.Fatalf("lost old version or counted a reread: %s", got)
	}
	// Negative control: keep the tool pair but remove the only old result.
	first.Messages[2].Result.Content = "[omitted]"
	if got := ask(); got != "beta-731" {
		t.Fatalf("negative control: %s", got)
	}
}
