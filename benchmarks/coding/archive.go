package coding

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/neobinary997/reins/batch"
	"github.com/neobinary997/reins/eval"
)

// Make each experiment specify its entire budget. Neither CLI defaults nor
// changes to the runner's defaults should change a saved configuration.
type experimentConfig struct {
	Suite        string `json:"suite,omitempty"`
	Scripted     string `json:"scripted,omitempty"`
	Model        string `json:"model,omitempty"`
	Prompt       string `json:"prompt,omitempty"`
	ReadStrategy string `json:"readStrategy,omitempty"`
	Repeats      int    `json:"repeats"`
	Parallelism  int    `json:"parallelism"`
	MaxRunTokens int64  `json:"maxRunTokens,omitempty"`
	MaxSteps     int    `json:"maxSteps"`
	Timeout      string `json:"timeout"`
}

// Reject duplicate settings too, especially for the execution budget.
func (c *experimentConfig) UnmarshalJSON(data []byte) error {
	var cfg experimentConfig
	fields := map[string]any{
		"suite": &cfg.Suite, "scripted": &cfg.Scripted, "model": &cfg.Model, "repeats": &cfg.Repeats, "parallelism": &cfg.Parallelism,
		"maxRunTokens": &cfg.MaxRunTokens, "maxSteps": &cfg.MaxSteps, "timeout": &cfg.Timeout, "prompt": &cfg.Prompt, "readStrategy": &cfg.ReadStrategy,
	}
	if arguments(data, fields) != nil {
		return errors.New("invalid configuration fields")
	}
	if fields["prompt"] == nil && cfg.Prompt == "" || fields["readStrategy"] == nil && cfg.ReadStrategy == "" {
		return errors.New("expected a non-empty version for prompt or readStrategy")
	}
	if fields["suite"] == nil && cfg.Suite == "" {
		return errors.New("expected a non-empty suite")
	}
	if fields["maxRunTokens"] == nil && (cfg.MaxRunTokens <= 0 || cfg.Model == "") {
		return errors.New("maxRunTokens requires a positive limit and a model")
	}
	delete(fields, "maxRunTokens")
	delete(fields, "suite")
	delete(fields, "prompt")
	delete(fields, "readStrategy")
	if len(fields) != 1 || (fields["model"] == nil && fields["scripted"] == nil) {
		return errors.New("invalid configuration: specify either scripted or model, plus repeats, parallelism, maxSteps and timeout exactly once")
	}
	*c = cfg
	return nil
}

var modelCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func (c experimentConfig) options() (batch.Options, error) {
	if c.Suite != "" && c.Suite != longLogSuite {
		return batch.Options{}, errors.New("unknown coding suite")
	}
	var variant string
	switch {
	case c.Model == "" && (c.Scripted == "reference" || c.Scripted == "regression"):
		if c.Prompt != "" || c.ReadStrategy != "" {
			return batch.Options{}, errors.New("prompt and readStrategy require a model configuration")
		}
		variant = "scripted-" + c.Scripted
	case c.Scripted == "" && modelCode.MatchString(c.Model):
		prompt := c.Prompt
		if prompt == "" {
			prompt = basePromptVersion
		}
		if prompt != basePromptVersion && prompt != finishPromptVersion {
			return batch.Options{}, errors.New("unknown coding prompt version")
		}
		variant = "bailian-" + c.Model + "-" + prompt
		if c.ReadStrategy != "" {
			if c.ReadStrategy != searchVersion {
				return batch.Options{}, errors.New("unknown read strategy")
			}
			variant += "-" + c.ReadStrategy
		}
	default:
		return batch.Options{}, errors.New("expected scripted reference/regression or a valid model code")
	}
	if c.Repeats < 1 || c.Parallelism < 1 || c.MaxSteps < 1 {
		return batch.Options{}, errors.New("repeats, parallelism and maxSteps must be positive")
	}
	timeout, err := time.ParseDuration(c.Timeout)
	if err != nil || timeout <= 0 {
		return batch.Options{}, errors.New("timeout must be a positive duration such as 5m")
	}
	if c.MaxRunTokens > 0 {
		variant += runBudgetVariant
	}
	return batch.Options{Variant: variant, Repeats: c.Repeats, Parallelism: c.Parallelism, Timeout: timeout}, nil
}

type experimentArchive struct {
	WallNS      *int64                       `json:"wallNS,omitempty"`
	Version     int                          `json:"version"`
	Config      experimentConfig             `json:"config"`
	Budget      *tokenBudget                 `json:"budget,omitempty"`
	Batch       batch.Archive                `json:"batch"`
	Inputs      map[string]*eval.Input       `json:"inputs,omitempty"`
	Diagnostics map[string]sampleDiagnostics `json:"diagnostics,omitempty"`
}

// Diagnostics are indexed by Run ID. Old archives have no measurements.
type sampleDiagnostics struct {
	Round       int             `json:"round"`
	CaseID      string          `json:"caseID"`
	WarningStep int             `json:"warningStep,omitempty"`
	BudgetEvent string          `json:"budgetEvent,omitempty"`
	Requests    *requestMetrics `json:"requests,omitempty"`
	toolDiagnostics
}

func (c *readCounts) UnmarshalJSON(data []byte) error {
	fields := map[string]any{"calls": &c.Calls, "rereads": &c.Rereads, "exactRereads": &c.ExactRereads}
	if arguments(data, fields) != nil || len(fields) != 0 {
		return errors.New("invalid read counts")
	}
	return nil
}

func (d sampleDiagnostics) matches(s batch.SampleResult) bool {
	if d.Round != s.Round || d.CaseID != s.CaseID || d.WorkspaceVersion < 0 || d.RepeatedTests < 0 ||
		d.RepeatedReadBytes < 0 || d.ReadBytes < d.RepeatedReadBytes {
		return false
	}
	// Each counted test and successful read consumes a distinct tool call.
	if s.Report != nil && d.RepeatedTests > s.Report.Summary.ToolsStarted {
		return false
	}
	if m := d.Requests; m != nil && s.Report != nil && m.Calls != s.Report.Summary.ModelCalls {
		return false
	}
	if c := d.Reads; c != nil {
		if c.Calls < 0 || c.ExactRereads < 0 || c.ExactRereads > c.Rereads ||
			c.Rereads > max(0, c.Calls-1) || (c.Calls == 0 && d.ReadBytes != 0) ||
			(c.Rereads > 0) != (d.RepeatedReadBytes > 0) ||
			(s.Report != nil && c.Calls > s.Report.Summary.ToolsStarted-d.RepeatedTests) {
			return false
		}
	}
	if d.FirstPublicPassStep == 0 {
		return d.StepsAfterPublicPass == nil
	}
	return d.WorkspaceVersion > 0 && d.FirstPublicPassStep > 0 && d.StepsAfterPublicPass != nil &&
		*d.StepsAfterPublicPass >= 0 && (s.Report == nil || s.Report.Summary.Steps-d.FirstPublicPassStep == *d.StepsAfterPublicPass)
}

func readJSON(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("%s: expected one JSON object", path)
	}
	return nil
}

func loadExperiment(path string) (batch.Result, error) {
	var a experimentArchive
	return a.load(path)
}

func (a *experimentArchive) load(path string) (batch.Result, error) {
	*a = experimentArchive{}
	if err := readJSON(path, a); err != nil {
		return batch.Result{}, err
	}
	if a.WallNS != nil && *a.WallNS < 0 {
		return batch.Result{}, errors.New("negative batch duration")
	}
	if a.Version != 1 {
		return batch.Result{}, fmt.Errorf("unsupported coding archive version %d", a.Version)
	}
	opts, err := a.Config.options()
	if err != nil {
		return batch.Result{}, err
	}
	var limit int64
	if a.Budget != nil {
		if a.Config.Model == "" || opts.Parallelism != 1 {
			return batch.Result{}, errors.New("unexpected token budget for configuration")
		}
		limit = a.Budget.MaxTokens
	}
	// Both builds can compare saved reports from either control.
	if a.Config.MaxRunTokens > 0 {
		base := strings.TrimSuffix(opts.Variant, runBudgetVariant)
		if a.Budget == nil || !strings.HasPrefix(a.Batch.ID, a.Batch.Variant+"-") ||
			(a.Batch.Variant != base+"-app-limit" && a.Batch.Variant != base+"-sdk-limit") {
			return batch.Result{}, errors.New("invalid run budget variant or missing batch budget")
		}
		opts.Variant = a.Batch.Variant
	}
	if a.Batch.Variant != opts.Variant || a.Batch.Repeats != opts.Repeats ||
		a.Batch.SuiteRevision != codingRevision(a.Config.Suite, a.Config.MaxSteps, opts.Timeout, limit, a.Config.MaxRunTokens) {
		return batch.Result{}, errors.New("archive configuration does not match batch")
	}
	if a.Config.Suite == longLogSuite && (len(a.Batch.Cases) != 1 || a.Batch.Cases[0].ID != longLogCase) {
		return batch.Result{}, errors.New("long log case does not match configuration")
	}
	for _, c := range a.Batch.Cases {
		if c.ID == longLogCase && a.Config.Suite != longLogSuite {
			return batch.Result{}, errors.New("unexpected long log case")
		}
		if !slices.Equal(c.Required, requiredChecks()) {
			return batch.Result{}, fmt.Errorf("unexpected required checks for %q", c.ID)
		}
	}
	result, err := a.Batch.Restore()
	if err != nil {
		return result, err
	}
	// Optional diagnostics must belong to this plan. Reports remain the
	// only source of verdicts, including for interrupted samples.
	if err := a.validateDiagnostics(result.Samples); err != nil {
		return batch.Result{}, err
	}
	if a.Inputs == nil {
		return result, nil
	}
	count := 0
	for _, s := range result.Samples {
		if s.RunID == "" {
			continue
		}
		in := a.Inputs[s.RunID]
		if in == nil || in.Trace.ID != s.RunID || in.Case.ID != s.CaseID || in.Trace.StopReason != s.StopReason {
			return batch.Result{}, fmt.Errorf("unmatched input for run %q", s.RunID)
		}
		expected := a.Config.MaxRunTokens
		if strings.HasSuffix(result.Variant, "-app-limit") {
			expected = 0
		}
		if !matchesRunLimit(in.Trace, expected) {
			return batch.Result{}, errors.New("trace token limit differs from configuration")
		}
		if err := in.Validate(); err != nil {
			return batch.Result{}, err
		}
		count++
	}
	if count != len(a.Inputs) {
		return batch.Result{}, errors.New("unexpected inputs outside the batch")
	}
	return result, nil
}

func (a experimentArchive) validateDiagnostics(samples []batch.SampleResult) error {
	matched := 0
	var warned, stopped bool
	for _, s := range samples {
		if s.RunID == "" {
			continue
		}
		d, ok := a.Diagnostics[s.RunID]
		if !ok && a.Budget == nil {
			continue
		}
		if !d.matches(s) || stopped {
			return fmt.Errorf("invalid diagnostics for run %q", s.RunID)
		}
		matched++
		if d.WarningStep != 0 {
			if a.Budget == nil || warned || d.WarningStep < 1 || d.WarningStep > a.Config.MaxSteps ||
				(s.Report != nil && d.WarningStep > s.Report.Summary.Steps) {
				return errors.New("invalid budget warning")
			}
			warned = true
		}
		if d.BudgetEvent != "" {
			if a.Budget == nil || a.Budget.stop() == nil || d.BudgetEvent != a.Budget.stop().Error() {
				return errors.New("invalid budget event")
			}
			stopped = true
		}
	}
	if matched != len(a.Diagnostics) {
		return errors.New("unexpected diagnostics outside the batch")
	}
	if a.Budget != nil && (a.Budget.stop() != nil) != stopped {
		return errors.New("missing budget event")
	}
	if a.Budget != nil && !a.Budget.matchesReports(samples) {
		return errors.New("token budget does not match reports")
	}
	return nil
}

// Publish a complete private file without replacing another run's archive,
// even when two processes race to publish to the same path.
func (a experimentArchive) save(path string, result batch.Result, inputs bool) error {
	archive, err := result.Archive()
	if err != nil {
		return err
	}
	a.Version, a.Batch = 1, archive
	if inputs {
		a.Inputs = make(map[string]*eval.Input)
		for _, s := range result.Samples {
			if s.Input != nil {
				a.Inputs[s.RunID] = s.Input
			}
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".codingbench-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encoder := json.NewEncoder(f)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(a), f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
