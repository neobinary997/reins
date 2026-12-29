package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

func main() {
	out := flag.String("out", "", "directory for JSON archives (includes source and test evidence)")
	live := flag.Bool("live", false, "run DeepSeek via Bailian (billable, requires Docker and DASHSCOPE_API_KEY)")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var err error
	if *live {
		err = deepSeek(ctx, *out)
	} else {
		err = demo(ctx, *out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func deepSeek(ctx context.Context, out string) error {
	key := os.Getenv("DASHSCOPE_API_KEY")
	// Keep credentials out of child processes, including the Docker CLI.
	if err := os.Unsetenv("DASHSCOPE_API_KEY"); err != nil {
		return err
	}
	if key == "" {
		return errors.New("live mode requires DASHSCOPE_API_KEY")
	}
	m, err := openai.New(openai.Config{
		BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
		Model:   "deepseek-v4.1-flash-1214",
		APIKey:  key,
	})
	if err != nil {
		return err
	}
	return execute(ctx, out, m, true, eval.Pass)
}

func demo(ctx context.Context, out string) error {
	if err := execute(ctx, out, scripted("fixed.go"), false, eval.Pass); err != nil {
		return err
	}
	return execute(ctx, out, scripted("broken.go"), false, eval.Fail)
}

func execute(ctx context.Context, out string, m reins.Model, isolated bool, want eval.Status) error {
	dir, err := os.MkdirTemp("", "reins-csv-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := prepare(dir, isolated)
	if err != nil {
		return err
	}
	a, runErr := run(ctx, p, m)
	record := a.Input.Trace
	if runErr != nil && record.ID == "" {
		return runErr
	}
	s := record.Summary()
	fmt.Printf("%s %s stop=%s steps=%d attempts=%d tools=%d duration=%s\n", m.Name, record.ID, record.StopReason, s.Steps, s.Attempts, s.ToolCalls, s.Duration.Round(time.Millisecond))
	for _, step := range record.Steps {
		fmt.Printf("  %d %s", step.Number, step.ModelCall.FinishReason)
		for _, attempt := range step.ModelCall.Attempts {
			if attempt.ErrorKind != "" {
				fmt.Printf(" [%s]", attempt.ErrorKind)
			}
		}
		for _, tool := range step.ToolCalls {
			fmt.Printf(" %s=%s", tool.Name, tool.Status)
		}
		fmt.Println()
	}
	if s.Usage.InputComplete && s.Usage.OutputComplete {
		fmt.Printf("  tokens input=%d output=%d\n", s.Usage.InputTokens, s.Usage.OutputTokens)
	}
	for _, r := range a.Report.Results {
		fmt.Printf("  %s=%s (%s)\n", r.Name, r.Status, r.Reason)
	}
	if out != "" && record.ID != "" {
		if err := os.MkdirAll(out, 0700); err != nil {
			return err
		}
		data, err := json.MarshalIndent(a, "", "  ")
		if err != nil {
			return err
		}
		path := filepath.Join(out, record.ID+".json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
		fmt.Println("  archive", path)
	}
	if runErr != nil {
		return runErr
	}
	if record.StopReason != trace.Completed || len(a.Report.Results) < 2 || a.Report.Results[0].Status != eval.Pass || a.Report.Results[1].Status != want {
		return errors.New("unexpected CSV acceptance outcome")
	}
	return nil
}
