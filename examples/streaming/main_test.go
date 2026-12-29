package main

import (
	"context"
	"errors"
	"testing"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/eval"
	"github.com/neobinary997/reins/trace"
)

func TestLibraryLookup(t *testing.T) {
	const expected = "找到了，请到二楼 A-17 书架取书。"
	for _, tc := range []struct {
		name, shelf, answer string
		capture             bool
		want                eval.Status
	}{
		{"correct", "二楼 A-17 书架", expected, true, eval.Pass},
		{"wrong shelf", "三楼 B-09 书架", "找到了，请到三楼 B-09 书架取书。", true, eval.Fail},
		{"missing book", "", "馆藏中没有这本书。", true, eval.Fail},
		{"default privacy", "二楼 A-17 书架", expected, false, eval.InsufficientEvidence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent, err := libraryAgent(map[string]string{"星图手册": tc.shelf}, 0)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			previews := make(map[string]string)
			opts := reins.RunOptions{OnTextDelta: func(_ context.Context, d reins.TextDelta) {
				previews[d.StepID] += d.Text
			}}
			if tc.capture {
				opts.Capture = func(_ context.Context, item reins.CaptureItem) trace.Content {
					if item.Kind == reins.FinalOutput {
						return trace.Content{State: trace.Complete, Text: item.Text}
					}
					return trace.Content{}
				}
			}
			result, err := agent.RunWith(ctx, "星图手册", opts)
			steps := result.Trace.Steps
			if err != nil || result.Trace.StopReason != trace.Completed || len(steps) != 2 ||
				result.Trace.Summary().ToolsStarted != 1 || result.Output != tc.answer ||
				previews[steps[0].ID] != "我来查一下《星图手册》的馆藏位置。" || previews[steps[1].ID] != tc.answer {
				t.Fatalf("previews %v, output %q, err %v", previews, result.Output, err)
			}
			report, err := eval.Evaluate(ctx, eval.Input{Case: eval.Case{ID: "shelf"}, Trace: result.Trace}, eval.OutputEquals(expected))
			if err != nil || len(report.Results) != 1 || report.Results[0].Status != tc.want {
				t.Fatalf("unexpected report %+v, err %v", report, err)
			}
		})
	}
}

func TestCancelLibraryPreview(t *testing.T) {
	agent, err := libraryAgent(nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var preview string
	result, err := agent.RunWith(ctx, "星图手册", reins.RunOptions{
		OnTextDelta: func(_ context.Context, d reins.TextDelta) {
			preview += d.Text
			cancel()
		},
	})
	if !errors.Is(err, context.Canceled) || preview != "我来查一下" || len(result.Messages) != 1 ||
		result.Trace.StopReason != trace.ContextCanceled || result.Trace.Summary().ToolsStarted != 0 {
		t.Fatalf("preview %q, result %+v, err %v", preview, result, err)
	}
}
