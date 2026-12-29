package openai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/neobinary997/reins"
	"github.com/neobinary997/reins/providers/openai"
)

func ExampleNew() {
	// Substitute a local HTTP endpoint so the example runs offline.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello!"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	model, err := openai.New(openai.Config{
		Model: "demo", APIKey: "example-key", BaseURL: server.URL + "/v1",
	})
	if err != nil {
		panic(err)
	}
	agent, err := reins.New(model)
	if err != nil {
		panic(err)
	}
	result, err := agent.Run(context.Background(), "Hello")
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Output, result.Trace.Summary().Attempts)
	// Output: Hello! 1
}
