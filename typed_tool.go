package reins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"
)

type toolProperty struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

type toolSchema struct {
	Type                 string                  `json:"type"`
	Properties           map[string]toolProperty `json:"properties"`
	Required             []string                `json:"required,omitempty"`
	AdditionalProperties bool                    `json:"additionalProperties"`
}

// NewTool builds a Tool from a flat struct of exported string, bool, int and
// float64 fields. The json tag names a field and omitempty makes it optional.
// The description tag supplies its model-visible description. Missing optional
// fields take their zero value. Invalid arguments return an error before execute.
func NewTool[T any](name, description string, execute func(context.Context, T) (string, error)) (Tool, error) {
	if name == "" || execute == nil {
		return Tool{}, errors.New("reins: tool name and Execute are required")
	}
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return Tool{}, errors.New("reins: tool arguments must be a struct")
	}
	schema := toolSchema{Type: "object", Properties: make(map[string]toolProperty)}
	fields := make(map[string]int, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		key, option, tagged := strings.Cut(field.Tag.Get("json"), ",")
		if key == "" {
			key = field.Name
		}
		if !field.IsExported() || field.Anonymous || key == "-" || !utf8.ValidString(key) || (tagged && option != "omitempty") {
			return Tool{}, fmt.Errorf("reins: unsupported tool field %s", field.Name)
		}
		if _, exists := fields[key]; exists {
			return Tool{}, fmt.Errorf("reins: duplicate tool field %q", key)
		}
		var kind string
		switch field.Type {
		case reflect.TypeFor[string]():
			kind = "string"
		case reflect.TypeFor[bool]():
			kind = "boolean"
		case reflect.TypeFor[int]():
			kind = "integer"
		case reflect.TypeFor[float64]():
			kind = "number"
		default:
			return Tool{}, fmt.Errorf("reins: unsupported tool field type %s", field.Type)
		}
		fields[key] = i
		schema.Properties[key] = toolProperty{Type: kind, Description: field.Tag.Get("description")}
		if !tagged {
			schema.Required = append(schema.Required, key)
		}
	}
	parameters, err := json.Marshal(schema)
	if err != nil {
		return Tool{}, err
	}
	return Tool{
		Definition: ToolDefinition{Name: name, Description: description, Parameters: parameters},
		Execute: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var args T
			if err := decodeToolArgs(raw, reflect.ValueOf(&args).Elem(), fields, schema.Required); err != nil {
				return "", err
			}
			return execute(ctx, args)
		},
	}, nil
}

func decodeToolArgs(raw json.RawMessage, args reflect.Value, fields map[string]int, required []string) error {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return errors.New("reins: invalid tool arguments JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return errors.New("reins: tool arguments must be an object")
	}
	seen := make(map[string]bool, len(fields))
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string) // A valid JSON object always has string keys.
		index, ok := fields[key]
		if !ok || seen[key] {
			return errors.New("reins: unknown or duplicate tool argument")
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if bytes.Equal(value, []byte("null")) || json.Unmarshal(value, args.Field(index).Addr().Interface()) != nil {
			return fmt.Errorf("reins: invalid value for tool argument %q", key)
		}
	}
	for _, key := range required {
		if !seen[key] {
			return fmt.Errorf("reins: missing tool argument %q", key)
		}
	}
	return nil
}
