// Package langfuse exports Reins traces and evaluation results to Langfuse v4.
package langfuse

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"strings"

	"github.com/neobinary997/reins/integrations/internal/otlp"
	"github.com/neobinary997/reins/integrations/otel"
	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
)

// Config specifies a project and an optional map of reviewed names.
// Unlisted model, provider, tool, variant and check names are hashed.
type Config struct {
	BaseURL, ProjectID, SecretKey string
	Client                        *http.Client
	Aliases                       map[string]string
}

// Client never reads ambient credentials or installs a global provider.
type Client struct {
	cfg    Config
	sender *otlp.Exporter
}

// NewFromEnv requires LANGFUSE_BASE_URL, LANGFUSE_PROJECT_ID and LANGFUSE_SECRET_KEY.
func NewFromEnv() (*Client, error) {
	return New(Config{BaseURL: os.Getenv("LANGFUSE_BASE_URL"), ProjectID: os.Getenv("LANGFUSE_PROJECT_ID"), SecretKey: os.Getenv("LANGFUSE_SECRET_KEY")})
}

// New validates project configuration. Only loopback endpoints may use plain HTTP.
func New(cfg Config) (*Client, error) {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if !otlp.Safe.MatchString(cfg.ProjectID) || cfg.SecretKey == "" || strings.IndexFunc(cfg.SecretKey, func(r rune) bool { return r <= 32 || r > 126 }) >= 0 {
		return nil, otel.ErrConfig
	}
	cfg.Aliases = maps.Clone(cfg.Aliases)
	sender, err := otlp.New(otel.Config{Endpoint: cfg.BaseURL + "/api/public/otel/v1/traces", Client: cfg.Client, ServiceName: "reins", Aliases: cfg.Aliases})
	if err != nil {
		return nil, err
	}
	return &Client{cfg, sender}, nil
}

func (c *Client) headers() http.Header {
	h := make(http.Header)
	h.Set("Authorization", "Bearer "+c.cfg.SecretKey)
	h.Set("langfuse-project-id", c.cfg.ProjectID)
	h.Set("x-langfuse-ingestion-version", "4")
	return h
}

func (c *Client) prepare(r trace.Run) (*collector.ExportTraceServiceRequest, otel.Result, error) {
	req, out, err := c.sender.Prepare(r)
	if err != nil {
		return nil, out, err
	}
	kinds := map[string]string{"reins.run": "agent", "reins.step": "span", "reins.model": "generation", "reins.attempt": "span", "reins.tool": "tool"}
	for _, s := range req.ResourceSpans[0].ScopeSpans[0].Spans {
		s.Attributes = append(s.Attributes, otlp.String("langfuse.observation.type", kinds[s.Name]), otlp.String("langfuse.trace.name", "reins.run"), otlp.String("langfuse.observation.metadata.stop_reason", string(r.StopReason)))
	}
	return req, out, nil
}

// ExportTrace exports a standalone trace. Use ExportBatch for experiment traces.
func (c *Client) ExportTrace(ctx context.Context, r trace.Run) (otel.Result, error) {
	req, out, err := c.prepare(r)
	if err != nil {
		return out, err
	}
	return c.sender.Send(ctx, req, out, c.headers(), jobAccepted)
}

// v4.107.0 returns a queue receipt, not proof of query visibility.
func jobAccepted(media string, body []byte) bool {
	var job struct{ Name, ID string }
	return media == "application/json" && json.Unmarshal(body, &job) == nil && job.Name == "otel-ingestion-job" && job.ID != ""
}
