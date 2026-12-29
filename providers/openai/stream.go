package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

type chunk struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Usage   *usage          `json:"usage"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index        *int   `json:"index"`
		FinishReason string `json:"finish_reason"`
		Delta        *struct {
			Role      string  `json:"role"`
			Content   *string `json:"content"`
			Refusal   string  `json:"refusal"`
			ToolCalls []struct {
				Index *int `json:"index"`
				toolCall
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

// Only metadata is available to the caller until the stream ends cleanly.
func readStream(ctx context.Context, body io.Reader, onText func(string)) (completion, error) {
	var result completion
	var stream streamedChoice
	limited := &io.LimitedReader{R: body, N: responseLimit + 1}
	reader := eventReader{Reader: bufio.NewReader(limited)}
	if prefix, _ := reader.Peek(3); bytes.Equal(prefix, []byte("\xef\xbb\xbf")) {
		reader.Discard(3)
	}
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		data, err := reader.nextEvent()
		if limited.N == 0 && reader.Buffered() == 0 {
			return result, errResponseTooLarge
		}
		if err != nil {
			return result, err
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			result.Choices = []choice{stream.finish()}
			return result, nil
		}
		var c chunk
		if json.Unmarshal(data, &c) != nil {
			return result, errors.New("openai: invalid JSON in chat completion stream")
		}
		if len(c.Error) != 0 && string(c.Error) != "null" {
			return result, errors.New("openai: provider reported a stream error")
		}
		if !mergeField(&stream.id, c.ID) || !mergeField(&result.Model, c.Model) {
			return result, errors.New("openai: inconsistent chat completion stream")
		}
		if c.Usage != nil {
			result.Usage = *c.Usage
			if len(c.Choices) == 0 {
				continue
			}
		}
		if err := stream.append(c, onText); err != nil {
			return result, err
		}
	}
}

type eventReader struct {
	*bufio.Reader
	afterCR bool
}

// SSE dispatches a message at a blank line. Comments and non-data fields
// contribute no payload. EOF without the protocol's [DONE] is a failed request.
func (r *eventReader) nextEvent() ([]byte, error) {
	var data bytes.Buffer
	var line []byte
	for {
		b, err := r.ReadByte()
		if err == io.EOF {
			return nil, fmt.Errorf("openai: stream ended before [DONE]: %w", io.ErrUnexpectedEOF)
		}
		if err != nil {
			return nil, err
		}
		// A lone CR also ends a line. Dispatch immediately without waiting
		// for another network read to distinguish CR from CRLF.
		if r.afterCR && b == '\n' {
			r.afterCR = false
			continue
		}
		r.afterCR = b == '\r'
		if !r.afterCR && b != '\n' {
			line = append(line, b)
			continue
		}
		if len(line) == 0 {
			if data.Len() == 0 {
				continue
			}
			return bytes.TrimSpace(data.Bytes()), nil
		}
		if !utf8.Valid(line) {
			return nil, errors.New("openai: invalid UTF-8 in chat completion stream")
		}
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data.Write(bytes.TrimPrefix(value, []byte(" ")))
			data.WriteByte('\n')
		}
		line = line[:0]
	}
}

type streamedChoice struct {
	id, reason    string
	text, refusal strings.Builder
	hasContent    bool
	calls         map[int]*streamedCall
}

type streamedCall struct {
	toolCall
	args strings.Builder
}

// Identifiers and names are normally sent once. A repeat must agree.
func mergeField(dst *string, value string) bool {
	if value == "" {
		return true
	}
	if *dst != "" && *dst != value {
		return false
	}
	*dst = value
	return true
}

func (s *streamedChoice) append(c chunk, onText func(string)) error {
	if len(c.Choices) != 1 || s.reason != "" {
		return errors.New("openai: unexpected streamed choice")
	}
	part := c.Choices[0]
	d := part.Delta
	if part.Index == nil || *part.Index != 0 || d == nil || (d.Role != "" && d.Role != "assistant") {
		return errors.New("openai: invalid streamed choice")
	}
	s.reason = part.FinishReason
	for _, fragment := range d.ToolCalls {
		if fragment.Index == nil || *fragment.Index < 0 {
			return errors.New("openai: invalid streamed tool index")
		}
		if s.calls == nil {
			s.calls = make(map[int]*streamedCall)
		}
		call := s.calls[*fragment.Index]
		if call == nil {
			call = &streamedCall{}
			s.calls[*fragment.Index] = call
		}
		if !mergeField(&call.ID, fragment.ID) || !mergeField(&call.Type, fragment.Type) ||
			!mergeField(&call.Function.Name, fragment.Function.Name) {
			return errors.New("openai: inconsistent streamed tool call")
		}
		call.args.WriteString(fragment.Function.Arguments)
	}
	if d.Content != nil {
		s.hasContent = true
		s.text.WriteString(*d.Content)
	}
	s.refusal.WriteString(d.Refusal)
	if s.refusal.Len() > 0 && (s.text.Len() > 0 || len(s.calls) > 0) {
		return errors.New("openai: conflicting refusal in chat completion stream")
	}
	if d.Content != nil && *d.Content != "" {
		onText(*d.Content)
	} else if d.Refusal != "" {
		onText(d.Refusal)
	}
	return nil
}

// Reuse the non-streaming reply checks. Never allocate by a wire index or
// accept a sparse tool batch that could silently drop a requested action.
func (s *streamedChoice) finish() choice {
	out := choice{FinishReason: s.reason}
	for i := 0; i < len(s.calls); i++ {
		call := s.calls[i]
		if call == nil {
			return choice{FinishReason: s.reason}
		}
		call.Function.Arguments = call.args.String()
		out.Message.ToolCalls = append(out.Message.ToolCalls, call.toolCall)
	}
	out.Message.Role = "assistant"
	if s.hasContent {
		text := s.text.String()
		out.Message.Content = &text
	}
	out.Message.Refusal = s.refusal.String()
	return out
}
