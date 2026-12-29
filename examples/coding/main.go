package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/providers/openai"
	"github.com/neobinary997/reins/trace"
)

func main() {
	out := flag.String("out", "", "directory for JSON archives (includes source and test evidence)")
	live := flag.Bool("live", false, "run DeepSeek via Bailian (billable, requires Docker and DASHSCOPE_API_KEY)")
	compare := flag.Bool("compare", false, "compare two saved experiment indexes offline: -compare baseline.json candidate.json")
	gate := flag.Bool("gate", false, "with -compare, require conclusive results and a passing candidate")
	flag.Parse()
	var err error
	if *compare {
		if *live || *out != "" || flag.NArg() != 2 {
			flag.Usage()
			os.Exit(2)
		}
		err = compareArchives(os.Stdout, flag.Arg(0), flag.Arg(1), *gate)
	} else {
		if *gate || flag.NArg() != 0 {
			flag.Usage()
			os.Exit(2)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		if *live {
			err = deepSeek(ctx, *out)
		} else {
			err = demo(ctx, *out)
		}
		cancel()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if *gate && !errors.Is(err, errGateRejected) {
			os.Exit(2)
		}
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
	return runCases(ctx, out, os.Stdout, os.Stderr, scenario{"live", m, true, eval.Pass})
}

type scenario struct {
	name     string
	model    reins.Model
	isolated bool
	want     eval.Status
}

func demo(ctx context.Context, out string) error {
	return runCases(ctx, out, os.Stdout, os.Stderr,
		scenario{"compatible", scripted("fixed.go"), false, eval.Pass},
		scenario{"regression", scripted("broken.go"), false, eval.Fail},
	)
}

// Run the two offline projects independently. Publish summaries in case order.
func runCases(ctx context.Context, out string, stdout, stderr io.Writer, cases ...scenario) error {
	start := time.Now()
	logger := log.New(stderr, "", 0)
	reports := make([]bytes.Buffer, len(cases))
	errs := make([]error, len(cases))
	var wg sync.WaitGroup
	for i, c := range cases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.execute(ctx, out, &reports[i], logger); err != nil {
				errs[i] = fmt.Errorf("%s: %w", c.name, err)
			}
		}()
	}
	wg.Wait()
	for i := range reports {
		if _, err := reports[i].WriteTo(stdout); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	_, err := fmt.Fprintf(stdout, "total=%s\n", time.Since(start).Round(time.Millisecond))
	return errors.Join(append(errs, err)...)
}

func (c scenario) execute(ctx context.Context, out string, w io.Writer, logger *log.Logger) error {
	start := time.Now()
	var index experimentIndex
	if out != "" {
		var err error
		index, err = c.startExperiment(out)
		if err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "reins-csv-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p, err := prepare(dir, c.isolated)
	if err != nil {
		return err
	}
	p.progress = &progress{log: logger, label: c.name}
	if c.isolated {
		if root, err := os.UserCacheDir(); err == nil {
			p.warmCache(ctx, filepath.Join(root, "reins", "coding"))
		}
	}
	a, runErr := run(ctx, p, c.model)
	record := a.Input.Trace
	if runErr != nil && record.ID == "" {
		return runErr
	}
	s := record.Summary()
	fmt.Fprintf(w, "[%s] %s %s stop=%s steps=%d attempts=%d tools=%d duration=%s acceptance=%s elapsed=%s\n",
		c.name, c.model.Name, record.ID, record.StopReason, s.Steps, s.Attempts, s.ToolCalls,
		s.Duration.Round(time.Millisecond), p.progress.acceptance.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	for _, step := range record.Steps {
		fmt.Fprintf(w, "  %d %s", step.Number, step.ModelCall.FinishReason)
		for _, attempt := range step.ModelCall.Attempts {
			if attempt.ErrorKind != "" {
				fmt.Fprintf(w, " [%s]", attempt.ErrorKind)
			}
		}
		for _, tool := range step.ToolCalls {
			fmt.Fprintf(w, " %s=%s", displayTool(tool.Name), tool.Status)
		}
		fmt.Fprintln(w)
	}
	if s.Usage.InputComplete && s.Usage.OutputComplete {
		fmt.Fprintf(w, "  tokens input=%d output=%d\n", s.Usage.InputTokens, s.Usage.OutputTokens)
	}
	for _, r := range a.Report.Results {
		fmt.Fprintf(w, "  %s=%s (%s)\n", r.Name, r.Status, r.Reason)
	}
	for _, r := range a.Report.Results {
		if r.Status == eval.Fail {
			fmt.Fprintf(w, "  first_failure=%s\n", r.Name)
			break
		}
	}
	if out != "" && record.ID != "" {
		path := filepath.Join(out, record.ID+".json")
		if err := writeJSON(path, a); err != nil {
			return errors.Join(runErr, err)
		}
		fmt.Fprintln(w, "  archive", path)
		index.Runs = []runReference{{CaseID: a.Input.Case.ID, RunID: record.ID}}
		if err := writeJSON(index.path(out), index); err != nil {
			return errors.Join(runErr, err)
		}
		fmt.Fprintln(w, "  experiment", index.path(out))
	}
	if runErr != nil {
		return runErr
	}
	if record.StopReason != trace.Completed || !matchesAcceptance(a.Report, c.want) {
		return errors.New("unexpected CSV acceptance outcome")
	}
	if c.want == eval.Fail {
		fmt.Fprintln(w, "  expected regression detected")
	}
	return nil
}
