package coding

import (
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
	"testing"

	"github.com/neobinary997/reins/batch"
)

func TestFinishCLIConfig(t *testing.T) {
	var base, candidate experimentConfig
	if err := readJSON("configs/deepseek.json", &base); err != nil {
		t.Fatal(err)
	}
	if err := readJSON("configs/deepseek-finish.json", &candidate); err != nil {
		t.Fatal(err)
	}
	if base.Prompt != "" || candidate.Prompt != "coding-finish-v1" {
		t.Fatal("unexpected control or candidate prompt")
	}
	candidate.Prompt = ""
	if candidate != base {
		t.Fatal("paired configurations differ beyond the prompt")
	}
	for _, field := range []string{
		`"prompt":"unknown"`, `"prompt":""`, `"prompt":null`, `"prompt":true`,
		`"prompt":"coding-v1","prompt":"coding-finish-v1"`,
	} {
		var cfg experimentConfig
		body := "{" + field + "," + liveTestConfig[1:]
		if err := json.Unmarshal([]byte(body), &cfg); err == nil {
			if _, err := cfg.options(); err == nil {
				t.Errorf("accepted %s", field)
			}
		}
	}
	for _, prompt := range []string{"coding-v1", "coding-finish-v1"} {
		body := `{"prompt":"` + prompt + `",` + liveTestConfig[1:]
		var cfg experimentConfig
		if err := json.Unmarshal([]byte(body), &cfg); err != nil {
			t.Fatal(err)
		}
		opts, err := cfg.options()
		if err != nil || opts.Variant != "bailian-fake-model-"+prompt {
			t.Fatalf("prompt=%s variant=%s err=%v", prompt, opts.Variant, err)
		}
		body = strings.Replace(body, `"model":"fake-model"`, `"scripted":"reference"`, 1)
		if err := json.Unmarshal([]byte(body), &cfg); err == nil {
			if _, err := cfg.options(); err == nil {
				t.Errorf("accepted scripted configuration with %s", prompt)
			}
		}
	}
}

func TestFinishCLIPairedArchives(t *testing.T) {
	systems := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 ||
			req.Messages[0].Role != "system" || req.Messages[1].Role != "user" || req.Messages[1].Content != "probe" {
			t.Error("unexpected request")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		select {
		case systems <- req.Messages[0].Content:
		default:
			t.Error("unexpected extra request")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"No changes made."}}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`)
	}))
	defer server.Close()
	t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
	t.Setenv("DASHSCOPE_BASE_URL", server.URL)
	repo := cliFixture(t)
	ctx := context.Background()
	run := func(name, config string) string {
		t.Helper()
		path := filepath.Join(repo, name+".json")
		cfg := filepath.Join(repo, name+"-config.json")
		if err := writeNewFile(cfg, config); err != nil {
			t.Fatal(err)
		}
		args := []string{"run", "-live", "-max-tokens", "30", "-config", cfg, "-out", path}
		if err := runCLI(ctx, repo, args, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		return path
	}
	base := run("base", liveTestConfig)
	candidate := run("candidate", `{"prompt":"coding-finish-v1",`+liveTestConfig[1:])
	combined := run("combined", `{"prompt":"coding-finish-v1","readStrategy":"search-v1",`+liveTestConfig[1:])
	if len(systems) != 3 {
		t.Fatalf("received %d requests", len(systems))
	}
	if control, finish := <-systems, <-systems; control != codingPrompt || !strings.HasPrefix(finish, control+"\n\nYou have 8 decisions left") {
		t.Fatalf("unexpected system prompts: control=%q finish=%q", control, finish)
	}
	if got := <-systems; !strings.HasPrefix(got, searchPrompt+"\n\nYou have 8 decisions left") {
		t.Fatalf("missing search or finish guidance: %s", got)
	}
	t.Setenv("DASHSCOPE_API_KEY", "")
	t.Setenv("DASHSCOPE_BASE_URL", "")
	t.Setenv("PATH", t.TempDir())
	var out bytes.Buffer
	if err := RunCLI(ctx, "", []string{"compare", base, candidate}, &out); err != nil ||
		!strings.Contains(out.String(), "model_calls=1->1 attempts=1->1 input_tokens=4->4 output_tokens=1->1 read_calls=0->0 rereads=0->0 exact_rereads=0->0") {
		t.Fatalf("paired usage: %s %v", out.String(), err)
	}
	out.Reset()
	if err := RunCLI(ctx, "", []string{"compare", "-json", base, candidate}, &out); err != nil {
		t.Fatal(err)
	}
	var diff batch.Comparison
	if err := json.Unmarshal(out.Bytes(), &diff); err != nil || diff.Totals.BothPassed != 1 || diff.Rates.Pairs != 1 {
		t.Fatalf("comparison: %s %v", out.String(), err)
	}
	for path, variant := range map[string]string{
		base: "bailian-fake-model-coding-v1", candidate: "bailian-fake-model-coding-finish-v1",
		combined: "bailian-fake-model-coding-finish-v1-search-v1",
	} {
		result, err := loadExperiment(path)
		if err != nil || result.Variant != variant {
			t.Fatalf("variant=%q err=%v", result.Variant, err)
		}
	}
	raw := string(read(t, candidate))
	bad := strings.Replace(raw, `"prompt": "coding-finish-v1"`, `"prompt": "coding-v1"`, 1)
	if bad == raw {
		t.Fatal("missing prompt in archive")
	}
	if err := os.WriteFile(candidate, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadExperiment(candidate); err == nil {
		t.Fatal("accepted prompt inconsistent with the batch variant")
	}
}
