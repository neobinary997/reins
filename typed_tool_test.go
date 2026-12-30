package reins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/neobinary997/reins"
)

func ExampleNewTool() {
	type readArgs struct {
		Path string `json:"path" description:"File to read"`
		Line int    `json:"line,omitempty" description:"One-based line number"`
	}
	read, err := reins.NewTool("read_file", "Read a file", func(_ context.Context, args readArgs) (string, error) {
		if args.Line == 0 {
			return args.Path, nil
		}
		return fmt.Sprintf("%s line %d", args.Path, args.Line), nil
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(string(read.Definition.Parameters))
	for _, raw := range []string{`{"path":"notes.txt"}`, `{"path":"notes.txt","line":3}`} {
		text, err := read.Execute(context.Background(), json.RawMessage(raw))
		if err != nil {
			panic(err)
		}
		fmt.Println(text)
	}
	// Output:
	// {"type":"object","properties":{"line":{"type":"integer","description":"One-based line number"},"path":{"type":"string","description":"File to read"}},"required":["path"],"additionalProperties":false}
	// notes.txt
	// notes.txt line 3
}

func ExampleNewTool_query() {
	type query struct {
		City   string  `json:"city"`
		Radius float64 `json:"radius_km"`
		Open   bool    `json:"open_now"`
	}
	tool, err := reins.NewTool("libraries", "Find nearby libraries", func(_ context.Context, q query) (string, error) {
		return fmt.Sprintf("%s, %.1f km, open now: %t", q.City, q.Radius, q.Open), nil
	})
	if err != nil {
		panic(err)
	}
	model := reins.Model{Name: "script", Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
		if len(req.Messages) == 1 {
			return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
				{ID: "a", Name: req.Tools[0].Name, Arguments: json.RawMessage(`{"city":"Oslo","radius_km":1.5,"open_now":true}`)},
			}}, nil
		}
		return reins.Reply{FinishReason: reins.FinishStop, Text: req.Messages[2].Result.Content}, nil
	}}
	agent, err := reins.New(model, tool)
	if err != nil {
		panic(err)
	}
	result, err := agent.Run(context.Background(), "Which libraries are open nearby?")
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Output)
	// Output:
	// Oslo, 1.5 km, open now: true
}

func TestNewToolArguments(t *testing.T) {
	type args struct {
		Name  string  `json:"name"`
		Count int     `json:"count,omitempty"`
		Flag  bool    `json:"flag,omitempty"`
		Price float64 `json:"price,omitempty"`
	}
	ctx := context.Background()
	calls := 0
	var got args
	failure := errors.New("lookup failed")
	tool, err := reins.NewTool("lookup", "Find an item", func(c context.Context, a args) (string, error) {
		if c != ctx {
			t.Fatal("lost context")
		}
		calls++
		got = a
		return "unavailable", failure
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`null`, `[]`, `"text"`, `{}`, `{"Name":"a"}`, `{"name":"a","other":0}`,
		`{"name":"a","name":"b"}`, `{"name":"a","\u006eame":"b"}`,
		`{"name":null}`, `{"name":"a","flag":null}`, `{"name":1}`, `{"name":"a","flag":0}`,
		`{"name":"a","count":"1"}`, `{"name":"a","count":1.2}`, `{"name":"a","count":9223372036854775808}`,
		`{"name":"a","price":1e999}`, `{"name":"a"} {}`, `{"name":"a",}`, `{"name":"a"`,
		"{\"name\":\"\xff\"}",
	} {
		if text, err := tool.Execute(ctx, json.RawMessage(raw)); err == nil || text != "" || calls != 0 {
			t.Fatalf("invalid input %q: %q, %v, calls %d", raw, text, err, calls)
		}
	}
	for _, tc := range []struct {
		raw  string
		want args
	}{
		{`{"name":"a","count":2,"price":1.25,"flag":true}`, args{Name: "a", Count: 2, Price: 1.25, Flag: true}},
		{`{"name":""}`, args{}},
	} {
		text, err := tool.Execute(ctx, json.RawMessage(tc.raw))
		if text != "unavailable" || !errors.Is(err, failure) || got != tc.want {
			t.Fatalf("input %q: %+v, %q, %v", tc.raw, got, text, err)
		}
	}
	if calls != 2 {
		t.Fatalf("calls: %d", calls)
	}
}

func TestNewToolDefinition(t *testing.T) {
	type args struct {
		Term   string `description:"Search term"`
		Limit  int    `json:",omitempty"`
		Active bool   `json:"active"`
	}
	tool, err := reins.NewTool("search", "Search", func(context.Context, args) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(tool.Definition.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"Term", "active"},
		"properties": map[string]any{
			"Term":   map[string]any{"type": "string", "description": "Search term"},
			"Limit":  map[string]any{"type": "integer"},
			"active": map[string]any{"type": "boolean"},
		},
	}
	if tool.Definition.Name != "search" || tool.Definition.Description != "Search" || !reflect.DeepEqual(schema, want) {
		t.Fatalf("definition: %+v, schema: %+v", tool.Definition, schema)
	}
}

func TestNewToolInvalidDefinition(t *testing.T) {
	type embedded struct{ Value string }
	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	check("non-struct", invalidToolType[string]())
	check("pointer", invalidToolType[*embedded]())
	check("nested", invalidToolType[struct{ Nested embedded }]())
	check("embedded", invalidToolType[struct{ embedded }]())
	check("unexported", invalidToolType[struct{ private string }]())
	check("slice", invalidToolType[struct{ Items []string }]())
	check("unsupported numeric type", invalidToolType[struct{ Value int64 }]())
	check("duplicate name", invalidToolType[struct {
		First  string
		Second int `json:"First"`
	}]())
	check("unsupported option", invalidToolType[struct {
		Value int `json:"value,string"`
	}]())
	check("ignored field", invalidToolType[struct {
		Value string `json:"-"`
	}]())
	_, err := reins.NewTool[embedded]("lookup", "", nil)
	check("nil callback", err)
	_, err = reins.NewTool("", "", func(context.Context, embedded) (string, error) { return "", nil })
	check("empty tool name", err)
}

func invalidToolType[T any]() error {
	_, err := reins.NewTool("lookup", "", func(context.Context, T) (string, error) { return "", nil })
	return err
}
