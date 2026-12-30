package coding

import (
	"bytes"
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
	"testing"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/providers/openai"
)

const (
	liveTestKey    = "synthetic-dashscope-key"
	liveTestConfig = `{"model":"fake-model","repeats":1,"parallelism":1,"maxSteps":8,"timeout":"1m"}`
)

func TestCodingCLILiveValidation(t *testing.T) {
	t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid configuration reached the model")
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	defer server.Close()
	t.Setenv("DASHSCOPE_BASE_URL", server.URL)
	repo := cliFixture(t)
	t.Setenv("PATH", repo+string(os.PathListSeparator)+"/bin")
	config := filepath.Join(repo, "config.json")
	out := filepath.Join(repo, "out.json")
	for _, tc := range []struct {
		name, body       string
		live, missingKey bool
	}{
		{"missing flag", liveTestConfig, false, false},
		{"scripted with flag", strings.Replace(liveTestConfig, `"model":"fake-model"`, `"scripted":"reference"`, 1), true, false},
		{"missing key", liveTestConfig, true, true},
		{"missing endpoint", liveTestConfig, true, false},
		{"mixed", `{"scripted":"reference",` + liveTestConfig[1:], true, false},
		{"unknown field", `{"apiKey":"secret",` + liveTestConfig[1:], true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.missingKey {
				t.Setenv("DASHSCOPE_API_KEY", "")
			}
			if tc.name == "missing endpoint" {
				t.Setenv("DASHSCOPE_BASE_URL", "")
			}
			if err := os.WriteFile(config, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"run", "-config", config, "-out", out}
			if tc.live {
				args = append(args, "-live", "-max-tokens", "30")
			}
			var stdout bytes.Buffer
			err := RunCLI(context.Background(), repo, args, &stdout)
			if err == nil || strings.Contains(err.Error()+stdout.String(), liveTestKey) {
				t.Fatalf("expected rejection without credentials, got %v", err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("unexpected archive: %v", err)
			}
		})
	}
}

func TestCodingCLILiveHTTPError(t *testing.T) {
	t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private response body", http.StatusForbidden)
	}))
	defer server.Close()
	t.Setenv("DASHSCOPE_BASE_URL", server.URL)
	repo := cliFixture(t)
	path := filepath.Join(repo, "failure.json")
	err := RunCLI(context.Background(), repo, []string{
		"run", "-live", "-max-tokens", "30", "-config", "configs/deepseek.json", "-out", path,
	}, io.Discard)
	var status *openai.HTTPError
	if !errors.As(err, &status) || status.StatusCode != http.StatusForbidden {
		t.Fatalf("expected provider status: %v", err)
	}
	for _, secret := range []string{"private response body", liveTestKey, server.URL} {
		if strings.Contains(err.Error(), secret) || bytes.Contains(read(t, path), []byte(secret)) {
			t.Fatal("provider details escaped into error or archive")
		}
	}
	r, err := loadExperiment(path)
	if err != nil || len(r.Samples) != 1 || r.Samples[0].Status != batch.Errored ||
		r.Samples[0].Outcome != eval.CaseUnknown || r.Samples[0].Report.Summary.Usage.InputComplete {
		t.Fatalf("provider failure counted as measured: %+v %v", r.Samples, err)
	}
}

func TestCodingCLILive(t *testing.T) {
	t.Setenv("DASHSCOPE_API_KEY", liveTestKey)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer "+liveTestKey ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "fake-model" {
			t.Error("invalid model request")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		want := map[string]bool{"list_files": true, "search": true, "read_file": true, "edit_file": true, "run_tests": true}
		for _, tool := range req.Tools {
			delete(want, tool.Function.Name)
		}
		if len(req.Tools) != 5 || len(want) != 0 || len(req.Messages) < 2 ||
			req.Messages[0].Role != "system" || req.Messages[0].Content == "" {
			t.Error("missing system prompt or coding tools")
			http.Error(w, "invalid prompt", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		last := req.Messages[len(req.Messages)-1]
		switch {
		case last.Role == "user" && strings.Contains(last.Content, "probe"):
			fmt.Fprint(w, `{"id":"first","model":"fake-model","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"edit","type":"function","function":{"name":"edit_file","arguments":"{\"path\":\"eval/check.go\",\"old_text\":\"eval/check.go\",\"new_text\":\"fixed\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`)
		case last.Role == "tool" && last.Content == "Updated eval/check.go":
			fmt.Fprint(w, `{"id":"second","model":"fake-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"Done"}}],"usage":{"prompt_tokens":15,"completion_tokens":2,"total_tokens":17}}`)
		default:
			t.Error("unexpected conversation")
			http.Error(w, "invalid conversation", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv("DASHSCOPE_BASE_URL", server.URL+"/v1")
	repo := cliFixture(t)
	t.Setenv("PATH", repo+string(os.PathListSeparator)+"/bin")
	for _, name := range []string{"git", "docker"} {
		path := filepath.Join(repo, name)
		script := strings.Replace(string(read(t, path)), "#!/bin/sh\n", `#!/bin/sh
if [ "${DASHSCOPE_API_KEY+x}" = x ] || [ "${DASHSCOPE_BASE_URL+x}" = x ]; then
    echo "model environment leaked to $0" >&2
    exit 1
fi
`, 1)
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(repo, "config.json")
	out := filepath.Join(repo, "out.json")
	if err := writeNewFile(config, liveTestConfig); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	args := []string{"run", "-live", "-max-tokens", "30", "-config", config, "-out", out}
	if err := RunCLI(context.Background(), repo, args, &stdout); err != nil {
		t.Fatal(err)
	}
	raw := read(t, out)
	if bytes.Contains(raw, []byte(liveTestKey)) || strings.Contains(stdout.String(), liveTestKey) ||
		bytes.Contains(raw, []byte(`"inputs"`)) || bytes.Contains(raw, []byte("TestHidden")) {
		t.Fatal("default output exposed credentials or private evidence")
	}
	if !strings.Contains(stdout.String(), "planned=1 covered=1 passed=1 failed=0 unknown=0") {
		t.Fatal(stdout.String())
	}
	t.Setenv("DASHSCOPE_API_KEY", "")
	t.Setenv("DASHSCOPE_BASE_URL", "")
	t.Setenv("PATH", t.TempDir())
	var restored bytes.Buffer
	if err := RunCLI(context.Background(), "", []string{"summary", out}, &restored); err != nil || restored.String() != stdout.String() {
		t.Fatalf("offline summary: %v %s", err, restored.String())
	}
	result, err := loadExperiment(out)
	if err != nil || len(result.Samples) != 1 || result.Samples[0].Report == nil {
		t.Fatalf("missing report: %v", err)
	}
	usage := result.Samples[0].Report.Summary.Usage
	if usage.InputTokens != 25 || usage.OutputTokens != 5 || !usage.InputComplete || !usage.OutputComplete {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}
