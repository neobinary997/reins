package coding

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/providers/openai"
)

const usage = `Usage:
  codingbench run -config CONFIG.json -out NEW.json [-live -max-tokens N] [-inputs] [-json]
  codingbench summary [-json] ARCHIVE.json
  codingbench compare [-json] BASELINE.json CANDIDATE.json

Run from the repository root with Docker and the pinned Git history.
-live allows billable calls using DASHSCOPE_BASE_URL and DASHSCOPE_API_KEY.
-max-tokens is required with -live (parallelism 1). One request may exceed
the batch input + output threshold. Progress is written to stderr.
-inputs includes task text, traces and private test evidence in the archive.
Summary and compare read saved reports offline. -json prints SDK statistics.
`

// RunCLI executes a codingbench command. Only run uses the repository.
// A failed task is a valid measurement. Interrupted or inconclusive runs
// return an error after saving any valid partial batch.
func RunCLI(ctx context.Context, repo string, args []string, out io.Writer) error {
	return runCLI(ctx, repo, args, out, os.Stderr)
}

func runCLI(ctx context.Context, repo string, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "help", "-h", "--help":
		_, err := io.WriteString(out, usage)
		return err
	case "run", "summary", "compare":
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print JSON statistics")
	var config, path string
	var inputs, live bool
	var maxTokens int64
	if args[0] == "run" {
		flags.StringVar(&config, "config", "", "experiment configuration")
		flags.StringVar(&path, "out", "", "new archive path")
		flags.BoolVar(&inputs, "inputs", false, "include private evaluation inputs")
		flags.BoolVar(&live, "live", false, "allow billable model requests")
		flags.Func("max-tokens", "batch token threshold", func(value string) error {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n <= 0 || maxTokens != 0 {
				return errors.New("specify one positive decimal threshold")
			}
			maxTokens = n
			return nil
		})
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, usage)
			return err
		}
		return fmt.Errorf("%w\n%s", err, usage)
	}
	switch args[0] {
	case "run":
		if flags.NArg() != 0 || config == "" || path == "" {
			return errors.New(usage)
		}
		if live != (maxTokens > 0) {
			return errors.New("specify -live and -max-tokens N together")
		}
		var budget *tokenBudget
		if live {
			budget = newBudget(maxTokens, stderr)
		}
		return runExperiment(ctx, repo, config, path, budget, inputs, *asJSON, out)
	case "summary":
		if flags.NArg() != 1 {
			return errors.New(usage)
		}
		var a experimentArchive
		r, err := a.load(flags.Arg(0))
		if err != nil {
			return err
		}
		return a.printSummary(out, r, *asJSON)
	default:
		if flags.NArg() != 2 {
			return errors.New(usage)
		}
		var left, right experimentArchive
		base, err := left.load(flags.Arg(0))
		if err != nil {
			return fmt.Errorf("baseline: %w", err)
		}
		candidate, err := right.load(flags.Arg(1))
		if err != nil {
			return fmt.Errorf("candidate: %w", err)
		}
		if left.Config.Parallelism != right.Config.Parallelism || left.Config.Model != right.Config.Model {
			return fmt.Errorf("%w: model or parallelism differs", eval.ErrInvalidInput)
		}
		diff, err := batch.Compare(base, candidate)
		if err != nil {
			return err
		}
		return printComparison(out, diff, *asJSON, left, right)
	}
}

func runExperiment(ctx context.Context, repo, config, path string, budget *tokenBudget, inputs, asJSON bool, out io.Writer) error {
	var cfg experimentConfig
	if err := readJSON(config, &cfg); err != nil {
		return err
	}
	opts, err := cfg.options()
	if err != nil {
		return err
	}
	a := experimentArchive{Config: cfg, Budget: budget, Diagnostics: make(map[string]sampleDiagnostics)}
	runner := codingRunner{
		repo: repo, suite: cfg.Suite, scripted: cfg.Scripted, maxSteps: cfg.MaxSteps, maxRunTokens: cfg.MaxRunTokens, diagnostics: a.Diagnostics, budget: budget,
		finishHints: cfg.Prompt == finishPromptVersion,
	}
	if (budget != nil) != (cfg.Model != "") {
		return errors.New("model configurations require -live, scripted configurations forbid it")
	}
	if budget != nil {
		if cfg.Parallelism != 1 {
			return errors.New("-max-tokens requires parallelism 1")
		}
		if err := runner.useBailian(cfg); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("archive %s: %w", path, os.ErrExist)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	opts.ID = fmt.Sprintf("%s-%x", opts.Variant, id)
	start := time.Now()
	result, runErr := runner.run(ctx, opts)
	elapsed := time.Since(start).Nanoseconds()
	a.WallNS = &elapsed
	if len(result.Samples) == 0 {
		return runErr
	}
	if err := a.save(path, result, inputs); err != nil {
		return errors.Join(runErr, fmt.Errorf("save archive %s: %w", path, err))
	}
	for _, s := range result.Samples {
		if s.Status != batch.Completed || s.Outcome == eval.CaseUnknown || (s.Report != nil && len(s.Report.Errors) != 0) {
			for _, stage := range s.Errors {
				var httpErr *openai.HTTPError
				if errors.As(stage.Err, &httpErr) {
					runErr = errors.Join(runErr, httpErr)
				}
			}
			runErr = errors.Join(runErr, fmt.Errorf("incomplete evaluation, inspect %s with codingbench summary", path))
			break
		}
	}
	return errors.Join(runErr, a.printSummary(out, result, asJSON))
}

func (a experimentArchive) printSummary(out io.Writer, result batch.Result, asJSON bool) error {
	s, err := result.Summary()
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(s)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "batch=%s variant=%s suite=%s repeats=%d\n", s.ID, s.Variant, s.SuiteRevision, s.Repeats)
	if a.WallNS != nil {
		fmt.Fprintf(&b, "wall_ns=%d\n", *a.WallNS)
	}
	if a.Budget != nil {
		fmt.Fprintf(&b, "budget %s\n", a.Budget.summary())
	}
	for _, sample := range result.Samples {
		fmt.Fprintf(&b, "round=%d case=%s status=%s outcome=%s", sample.Round, sample.CaseID, sample.Status, sample.Outcome)
		if sample.RunID != "" {
			fmt.Fprintf(&b, " stop=%s run=%s", sample.StopReason, sample.RunID)
		}
		for _, e := range sample.Errors {
			fmt.Fprintf(&b, " error_stage=%s", e.Stage)
		}
		if sample.Report != nil {
			stats := sample.Report.Summary
			fmt.Fprintf(&b, " steps=%d attempts=%d tools=%d", stats.Steps, stats.Attempts, stats.ToolsStarted)
			if u := stats.Usage; u.InputComplete && u.OutputComplete {
				fmt.Fprintf(&b, " input_tokens=%d output_tokens=%d", u.InputTokens, u.OutputTokens)
			}
			for _, check := range sample.Report.Results {
				fmt.Fprintf(&b, " %s=%s", check.Name, check.Status)
			}
			for _, e := range sample.Report.Errors {
				fmt.Fprintf(&b, " %s=check_error", e.Name)
			}
		}
		if d, ok := a.Diagnostics[sample.RunID]; ok {
			if m := d.Requests; m != nil {
				fmt.Fprintf(&b, " request_bytes_before=%d request_bytes_after=%d changed_requests=%d", m.Before, m.After, m.Changed)
			}
			if d.WarningStep != 0 {
				fmt.Fprintf(&b, " warning_step=%d", d.WarningStep)
			}
			if d.BudgetEvent != "" {
				fmt.Fprintf(&b, " budget_event=%s", d.BudgetEvent)
			}
			fmt.Fprintf(&b, " workspace_version=%d repeated_tests=%d read_bytes=%d repeated_read_bytes=%d",
				d.WorkspaceVersion, d.RepeatedTests, d.ReadBytes, d.RepeatedReadBytes)
			if d.StepsAfterPublicPass != nil {
				fmt.Fprintf(&b, " first_public_pass_step=%d steps_after_public_pass=%d", d.FirstPublicPassStep, *d.StepsAfterPublicPass)
			}
			if r := d.Reads; r != nil {
				fmt.Fprintf(&b, " read_calls=%d rereads=%d exact_rereads=%d", r.Calls, r.Rereads, r.ExactRereads)
			}
		}
		b.WriteByte('\n')
	}
	t := s.Totals
	fmt.Fprintf(&b, "planned=%d covered=%d passed=%d failed=%d unknown=%d\n", t.Planned, t.Covered, t.Passed, t.Failed, t.Unknown)
	_, err = io.WriteString(out, b.String())
	return err
}

func printComparison(out io.Writer, diff batch.Comparison, asJSON bool, left, right experimentArchive) error {
	if asJSON {
		return json.NewEncoder(out).Encode(diff)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "baseline=%s candidate=%s\n", diff.BaselineID, diff.CandidateID)
	fmt.Fprintf(&b, "wall_ns=%s->%s covered=%d->%d passed=%d->%d\n", left.wallTime(), right.wallTime(),
		diff.Baseline.Covered, diff.Candidate.Covered, diff.Baseline.Passed, diff.Candidate.Passed)
	ls, rs := indexSamples(left), indexSamples(right)
	var input, output, repeats pairedTotals
	for i, round := range diff.Rounds {
		for _, c := range round.Cases {
			fmt.Fprintf(&b, "round=%d case=%s change=%s", i+1, c.CaseID, c.Change)
			for _, check := range c.Checks {
				if check.Baseline != check.Candidate {
					fmt.Fprintf(&b, " %s=%s->%s", check.Name, check.Baseline, check.Candidate)
				}
			}
			if c.Change == eval.BothPassed {
				base, candidate := c.Baseline.Summary, c.Candidate.Summary
				fmt.Fprintf(&b, " model_calls=%d->%d attempts=%d->%d", base.ModelCalls, candidate.ModelCalls, base.Attempts, candidate.Attempts)
				x, y := base.Usage, candidate.Usage
				if x.InputComplete && y.InputComplete {
					fmt.Fprintf(&b, " input_tokens=%d->%d", x.InputTokens, y.InputTokens)
					input.add(x.InputTokens, y.InputTokens)
				}
				if x.OutputComplete && y.OutputComplete {
					fmt.Fprintf(&b, " output_tokens=%d->%d", x.OutputTokens, y.OutputTokens)
					output.add(x.OutputTokens, y.OutputTokens)
				}
				a, z := left.Diagnostics[c.Baseline.RunID], right.Diagnostics[c.Candidate.RunID]
				if x, y := a.Reads, z.Reads; x != nil && y != nil {
					fmt.Fprintf(&b, " read_calls=%d->%d rereads=%d->%d exact_rereads=%d->%d", x.Calls, y.Calls, x.Rereads, y.Rereads, x.ExactRereads, y.ExactRereads)
					l, r := x.ExactRereads+a.RepeatedTests, y.ExactRereads+z.RepeatedTests
					fmt.Fprintf(&b, " repeated_tests=%d->%d repeat_calls=%d->%d", a.RepeatedTests, z.RepeatedTests, l, r)
					repeats.add(int64(l), int64(r))
				} else {
					b.WriteString(" repeat_calls=unknown")
				}
				fmt.Fprintf(&b, " tools=%d->%d", base.ToolsStarted, candidate.ToolsStarted)
			}
			key := position{i + 1, c.CaseID}
			l, r := ls[key], rs[key]
			fmt.Fprintf(&b, " status=%s->%s runs=%s->%s", l.Status, r.Status, l.RunID, r.RunID)
			b.WriteByte('\n')
		}
	}
	input.print(&b, "input_tokens")
	output.print(&b, "output_tokens")
	repeats.print(&b, "repeat_calls")
	t := diff.Totals
	fmt.Fprintf(&b, "planned=%d pairs=%d improved=%d regressed=%d both_passed=%d both_failed=%d inconclusive=%d\n", t.Planned, diff.Rates.Pairs, t.Improved, t.Regressed, t.BothPassed, t.BothFailed, t.Inconclusive)
	_, err := io.WriteString(out, b.String())
	return err
}
