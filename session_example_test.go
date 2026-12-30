package reins_test

import (
	"context"
	"fmt"

	"github.com/neobinary997/reins"
)

func ExampleAgent_NewSession() {
	model := reins.Model{
		Name: "script",
		Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			if len(req.Messages) == 1 {
				return reins.Reply{Text: "Noted.", FinishReason: reins.FinishStop}, nil
			}
			return reins.Reply{Text: req.Messages[0].Text, FinishReason: reins.FinishStop}, nil
		},
	}
	agent, err := reins.New(model)
	if err != nil {
		panic(err)
	}
	session := agent.NewSession()
	ctx := context.Background()
	first, err := session.Run(ctx, "Keep the CSV API compatible.")
	if err != nil {
		panic(err)
	}
	next, err := session.Run(ctx, "What constraint did I give you?")
	if err != nil {
		panic(err)
	}
	fmt.Println(next.Output)
	fmt.Println("Turns:", len(session.History()))
	fmt.Println("New messages:", len(next.Messages))
	fmt.Println("Separate runs:", first.Trace.ID != next.Trace.ID)
	// Output:
	// Keep the CSV API compatible.
	// Turns: 2
	// New messages: 2
	// Separate runs: true
}

func ExampleAgent_RestoreSession() {
	agent, err := reins.New(reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		return reins.Reply{Text: req.Messages[0].Text, FinishReason: reins.FinishStop}, nil
	}})
	if err != nil {
		panic(err)
	}
	// Load previously committed turns from application storage.
	turns := []reins.Turn{{RunID: "prior", Messages: []reins.Message{
		{Role: reins.RoleUser, Text: "Keep the API compatible."},
		{Role: reins.RoleAssistant, Text: "Noted."},
	}}}
	session, err := agent.RestoreSession(turns)
	if err != nil {
		panic(err)
	}
	next, err := session.Run(context.Background(), "What was my requirement?")
	if err != nil {
		panic(err)
	}
	fmt.Println(next.Output, len(session.History()))
	// Output: Keep the API compatible. 2
}
