package eval_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func ExampleEvaluate() {
	// The saved run completed normally. Its default trace omits the model input.
	var run trace.Run
	err := json.Unmarshal([]byte(`{
		"Version":1, "ID":"run-42", "Status":"succeeded", "StopReason":"completed",
		"Steps":[{"Number":1,"ModelCall":{"ID":"model-1","Attempts":[{"InputTokens":12}]}}]
	}`), &run)
	if err != nil {
		panic(err)
	}

	in := eval.Input{
		Case:  eval.Case{ID: "csv", Metadata: map[string]string{"constraint": "Keep the old API."}},
		Trace: run,
		Evidence: []eval.Evidence{{
			RunID: "run-42", Name: "compatibility",
			Content: trace.Content{State: trace.Complete, Text: "failed"},
		}},
	}
	compatibility := eval.Check{Name: "compatibility", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		status, ok := in.EvidenceText("compatibility", "")
		if !ok {
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "test report missing"}, nil
		}
		switch status {
		case "passed":
			return eval.Verdict{Status: eval.Pass, Reason: "compatibility tests passed"}, nil
		case "failed":
			return eval.Verdict{Status: eval.Fail, Reason: "compatibility tests failed"}, nil
		default:
			return eval.Verdict{}, fmt.Errorf("unrecognized test report")
		}
	}}
	instruction := eval.Check{Name: "instruction", Evaluate: func(_ context.Context, in eval.Input) (eval.Verdict, error) {
		if len(in.Trace.Steps) == 0 || in.Trace.Steps[0].Number != 1 {
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "first step unavailable"}, nil
		}
		text, ok := eval.CompleteText(in.Trace.Steps[0].ModelCall.Input)
		if !ok {
			return eval.Verdict{Status: eval.InsufficientEvidence, Reason: "model input unavailable"}, nil
		}
		var request struct{ System string }
		if err := json.Unmarshal([]byte(text), &request); err != nil {
			return eval.Verdict{}, err
		}
		if request.System != in.Case.Metadata["constraint"] {
			return eval.Verdict{Status: eval.Fail, Reason: "first system instruction differs"}, nil
		}
		return eval.Verdict{Status: eval.Pass, Reason: "first system instruction matches"}, nil
	}}

	report, err := eval.Evaluate(context.Background(), in, compatibility, instruction, eval.InputTokenLimit(20))
	if err != nil {
		panic(err)
	}
	fmt.Println(report.RunID, run.StopReason)
	for _, r := range report.Results {
		fmt.Println(r.Name, r.Status)
	}
	for _, failure := range report.Errors {
		fmt.Println(failure.Name, "check error")
	}
	// Output:
	// run-42 completed
	// compatibility fail
	// instruction insufficient_evidence
	// input_token_limit pass
}
