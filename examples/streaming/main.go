// Command streaming demonstrates a two-step library lookup with an offline model.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/neobinary997/reins"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	agent, err := libraryAgent(map[string]string{"星图手册": "二楼 A-17 书架"}, 220*time.Millisecond)
	if err != nil {
		log.Fatal(err)
	}

	var step string
	result, err := agent.RunWith(ctx, "星图手册", reins.RunOptions{
		OnTextDelta: func(_ context.Context, d reins.TextDelta) {
			if step != "" && step != d.StepID {
				fmt.Println()
			}
			step = d.StepID
			fmt.Print(d.Text)
		},
	})
	fmt.Println()
	if err != nil {
		log.Fatalf("预览中断，%v", err)
	}
	fmt.Printf("%s · %d 步 · %d 次查询\n", result.Trace.StopReason, len(result.Trace.Steps), result.Trace.Summary().ToolsStarted)
}

type lookup struct {
	Title string `json:"title"`
}

func libraryAgent(catalog map[string]string, interval time.Duration) (*reins.Agent, error) {
	find := reins.Tool{
		Definition: reins.ToolDefinition{
			Name: "find_book", Description: "Find the shelf for a book title.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}},"required":["title"]}`),
		},
		Execute: func(_ context.Context, args json.RawMessage) (string, error) {
			var book lookup
			if err := json.Unmarshal(args, &book); err != nil || book.Title == "" {
				return "缺少书名", fmt.Errorf("invalid book title")
			}
			return catalog[book.Title], nil
		},
	}
	script := reins.Model{Name: "librarian", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		var parts []string
		reply := reins.Reply{FinishReason: reins.FinishStop}
		switch {
		case last.Result == nil:
			parts = []string{"我来查一下", "《" + last.Text + "》", "的馆藏位置。"}
			args, err := json.Marshal(lookup{Title: last.Text})
			if err != nil {
				return reins.Reply{}, err
			}
			reply.FinishReason = reins.FinishToolCalls
			reply.Calls = []reins.ToolCall{{ID: "lookup", Name: "find_book", Arguments: args}}
		case last.Result.ErrorKind != "":
			parts = []string{"查询失败，", "请检查书名。"}
		case last.Result.Content == "":
			parts = []string{"馆藏中", "没有这本书。"}
		default:
			parts = []string{"找到了，", "请到", last.Result.Content, "取书。"}
		}

		// Pace the scripted model so the preview is visible in a terminal.
		if req.OnTextDelta != nil {
			for i, part := range parts {
				if i > 0 && interval > 0 {
					select {
					case <-ctx.Done():
						return reins.Reply{}, ctx.Err()
					case <-time.After(interval):
					}
				}
				req.OnTextDelta(part)
				if err := ctx.Err(); err != nil {
					return reins.Reply{}, err
				}
			}
		}
		reply.Text = strings.Join(parts, "")
		return reply, nil
	}}
	return reins.New(script, find)
}
