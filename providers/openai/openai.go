// Package openai adapts OpenAI Chat Completions to model.Model.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/neobinary997/reins/model"
)

// Config identifies a model and its Chat Completions endpoint.
type Config struct {
	Model  string
	APIKey string
	// BaseURL defaults to https://api.openai.com/v1. Include the API prefix,
	// but omit /chat/completions. Plain HTTP is limited to loopback hosts.
	BaseURL string
	// HTTPClient supplies the transport, cookie jar and timeout. The adapter
	// never follows redirects. Set a context deadline to bound the whole run.
	HTTPClient *http.Client
}

// HTTPError reports an unsuccessful response without exposing the response body.
type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("openai: chat completions returned HTTP %d", e.StatusCode)
}

// New creates a reusable model. It requires an explicit model name and API key,
// performs no network I/O and does not automatically retry failed requests.
func New(cfg Config) (model.Model, error) {
	if strings.TrimSpace(cfg.Model) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		return model.Model{}, errors.New("openai: model and API key are required")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return model.Model{}, errors.New("openai: invalid base URL")
	}
	host := base.Hostname()
	local := host == "localhost" || net.ParseIP(host).IsLoopback()
	if base.Scheme != "https" && !(base.Scheme == "http" && local) {
		return model.Model{}, errors.New("openai: base URL requires HTTPS outside loopback")
	}
	provider := host
	if host == "api.openai.com" {
		provider = "openai"
	}
	client := &http.Client{}
	if c := cfg.HTTPClient; c != nil {
		client.Transport, client.Jar, client.Timeout = c.Transport, c.Jar, c.Timeout
	}
	if client.Transport == nil {
		client.Transport = http.DefaultTransport
	}
	client.Transport = noRedirectTransport{client.Transport}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	api := adapter{
		client:   client,
		endpoint: base.JoinPath("chat/completions").String(),
		key:      cfg.APIKey,
		model:    cfg.Model,
		provider: provider,
	}
	return model.Model{Name: cfg.Model, Generate: api.generate}, nil
}

// http.Client parses Location before calling CheckRedirect. Discard it at the
// transport boundary so malformed headers still yield a status-only HTTPError.
type noRedirectTransport struct{ http.RoundTripper }

func (t noRedirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if err == nil && resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "" {
		clean := *resp
		clean.Header = resp.Header.Clone()
		clean.Header.Del("Location")
		return &clean, nil
	}
	return resp, err
}

// Preserve cancellation for custom transports that implement the legacy hook.
func (t noRedirectTransport) CancelRequest(req *http.Request) {
	if c, ok := t.RoundTripper.(interface{ CancelRequest(*http.Request) }); ok {
		c.CancelRequest(req)
	}
}

type adapter struct {
	client   *http.Client
	endpoint string
	key      string
	model    string
	provider string
}

func (a adapter) generate(ctx context.Context, input model.Request) (model.Reply, error) {
	body, err := encodeRequest(a.model, input)
	if err != nil {
		return model.Reply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, bytes.NewReader(body))
	if err != nil {
		return model.Reply{}, err
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	req.Header.Set("Content-Type", "application/json")
	if input.OnTextDelta != nil {
		req.Header.Set("Accept", "text/event-stream")
	}
	if err := ctx.Err(); err != nil {
		return model.Reply{}, err
	}

	attempt := model.Attempt{Provider: a.provider, Model: a.model, StartedAt: time.Now()}
	result, err := a.complete(req, input.OnTextDelta)
	attempt.EndedAt, attempt.Err = time.Now(), err
	if result.Model != "" {
		attempt.Model = result.Model
	}
	attempt.InputTokens, attempt.OutputTokens = result.Usage.Prompt, result.Usage.Completion
	reply := result.reply()
	reply.Attempts = []model.Attempt{attempt}
	return reply, err
}

const responseLimit = 16 << 20

var errResponseTooLarge = errors.New("openai: response exceeds 16 MiB")

func (a adapter) complete(req *http.Request, onText func(string)) (completion, error) {
	resp, err := a.client.Do(req)
	if err != nil {
		return completion{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return completion{}, &HTTPError{StatusCode: resp.StatusCode}
	}
	if onText != nil {
		return readStream(req.Context(), resp.Body, onText)
	}
	// Read a bounded, single JSON document before accepting any tool calls.
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return completion{}, err
	}
	if len(data) > responseLimit {
		return completion{}, errResponseTooLarge
	}
	var result completion
	if err := json.Unmarshal(data, &result); err != nil {
		return completion{}, fmt.Errorf("openai: decode chat completion: %w", err)
	}
	return result, nil
}
