// Command approval runs one offline library reservation across several processes.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/neobinary997/reins"
)

func main() {
	dir := flag.String("dir", "", "private directory shared by the example processes")
	flag.Parse()
	if *dir == "" || flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: approval -dir DIR start | inspect ID | approve ID | reject ID | continue ID")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := run(ctx, *dir, flag.Args())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(output)
}

func run(ctx context.Context, dir string, args []string) (string, error) {
	store := reins.FileCheckpoints{Dir: dir}
	if len(args) == 2 && args[0] == "inspect" {
		pause, err := reins.InspectCheckpoint(ctx, store, args[1])
		if err != nil {
			return "", err
		}
		if pause.Call == nil {
			return fmt.Sprintf("步骤 %s 已结束，可继续生成答复。", pause.StepID), nil
		}
		return fmt.Sprintf("步骤 %s 等待审批\n工具 %s，参数 %s", pause.StepID, pause.Call.Name, pause.Call.Arguments), nil
	}

	agent, err := reins.New(reins.Model{Name: "librarian", Generate: generate}, reins.Tool{
		Definition: reins.ToolDefinition{Name: "reserve_book", Description: "Simulate a library reservation."},
		Execute: func(_ context.Context, raw json.RawMessage) (string, error) {
			var request struct{ Title string }
			if err := json.Unmarshal(raw, &request); err != nil || request.Title != "星图手册" {
				return "", errors.New("invalid reservation")
			}
			return "《" + request.Title + "》模拟预约成功。", nil
		},
	})
	if err != nil {
		return "", err
	}
	opts := reins.RunOptions{
		Checkpoints: store, Revision: "library-v1", MaxSteps: 2,
		// Hand off to a fresh process after the tool batch, too.
		PauseAfterStep: true,
		CheckTool: func(context.Context, reins.ToolCall) (bool, error) {
			return false, reins.ErrApprovalRequired
		},
	}
	var result reins.Result
	switch {
	case len(args) == 1 && args[0] == "start":
		result, err = agent.RunWith(ctx, "帮我预约《星图手册》。", opts)
	case len(args) == 2 && (args[0] == "approve" || args[0] == "reject" || args[0] == "continue"):
		result, err = agent.Resume(ctx, args[1], reins.Decision(args[0]), opts)
	default:
		return "", errors.New("expected start or inspect/approve/reject/continue with a checkpoint ID")
	}
	if err != nil {
		return "", err
	}
	if result.Pause != nil {
		return result.Pause.ID, nil
	}
	return fmt.Sprintf("%s\nRun %s · %d 步 · 工具执行 %d 次", result.Output, result.Trace.ID,
		len(result.Trace.Steps), result.Trace.Summary().ToolsStarted), nil
}

func generate(_ context.Context, req reins.Request) (reins.Reply, error) {
	last := req.Messages[len(req.Messages)-1]
	if last.Result == nil {
		return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
			{ID: "reserve", Name: "reserve_book", Arguments: json.RawMessage(`{"title":"星图手册"}`)},
		}}, nil
	}
	text := last.Result.Content
	switch last.Result.ErrorKind {
	case "":
	case "rejected":
		text = "已拒绝预约。"
	default:
		return reins.Reply{}, errors.New("reservation failed")
	}
	return reins.Reply{Text: text, FinishReason: reins.FinishStop}, nil
}
