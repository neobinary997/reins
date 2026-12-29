package reins_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/neobinary997/reins"
)

func Example() {
	files := map[string]string{"README.md": "Run go test ./... to test the project."}
	read := reins.Tool{
		Definition: reins.ToolDefinition{
			Name:        "read_file",
			Description: "Read a file from the in-memory project.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		},
		Execute: func(_ context.Context, args json.RawMessage) (string, error) {
			var input struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(args, &input); err != nil {
				return "", err
			}
			content, ok := files[input.Path]
			if !ok {
				return "", fmt.Errorf("unknown file %q", input.Path)
			}
			return content, nil
		},
	}

	model := reins.Model{
		Name: "scripted",
		Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			last := req.Messages[len(req.Messages)-1]
			if last.Result != nil {
				return reins.Reply{
					Text:         "README: " + last.Result.Content,
					FinishReason: reins.FinishStop,
				}, nil
			}
			return reins.Reply{
				Calls: []reins.ToolCall{{
					ID:        "read-1",
					Name:      "read_file",
					Arguments: json.RawMessage(`{"path":"README.md"}`),
				}},
				FinishReason: reins.FinishToolCalls,
			}, nil
		},
	}

	agent, err := reins.New(model, read)
	if err != nil {
		panic(err)
	}
	result, err := agent.Run(context.Background(), "How do I test this project?")
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Output)
	fmt.Println("Steps:", len(result.Trace.Steps))
	// Output:
	// README: Run go test ./... to test the project.
	// Steps: 2
}
