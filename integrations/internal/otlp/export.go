package otlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neobinary997/reins/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

// Config uses a full traces endpoint. Aliases maps reviewed model, provider
// and tool names to safe labels. Unlisted names are hashed.
type Config struct {
	Endpoint, ServiceName string
	Client                *http.Client
	Aliases               map[string]string
}

// State describes receipt, not visibility in the destination.
type State string

const (
	NotAttempted State = ""
	Accepted     State = "accepted"
	Rejected     State = "rejected"
	Unknown      State = "unknown"
	Partial      State = "partial"
	Warning      State = "warning"
)

// Result reports only aggregate refusals. Diagnostics never include server text.
type Result struct {
	TraceID, RootID string
	State           State
	Spans           int
	RejectedSpans   int64
	Diagnostics     []string
}

var (
	ErrConfig    = errors.New("invalid exporter configuration")
	ErrInput     = errors.New("inconsistent or incomplete export input")
	ErrSize      = errors.New("export size limit exceeded")
	ErrResponse  = errors.New("invalid export response")
	ErrTransport = errors.New("export transport failed")
	ErrPartial   = errors.New("partial rejection")
)

// HTTPError reports the status code without exposing URLs or response bodies.
type HTTPError int

func (e HTTPError) Error() string        { return fmt.Sprintf("export HTTP %d", int(e)) }
func (e HTTPError) Is(target error) bool { return e == 413 && target == ErrSize }

// Exporter is safe for concurrent exports with independent immutable records.
type Exporter struct{ cfg Config }

var Safe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "#%\\") || u.Path != "" && path.Clean(u.Path) != u.Path {
		return false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// New validates configuration without contacting the collector.
func New(cfg Config) (*Exporter, error) {
	if !validURL(cfg.Endpoint) || !strings.HasSuffix(cfg.Endpoint, "/v1/traces") || !Safe.MatchString(cfg.ServiceName) {
		return nil, ErrConfig
	}
	for _, alias := range cfg.Aliases {
		if !Safe.MatchString(alias) {
			return nil, ErrConfig
		}
	}
	cfg.Aliases = maps.Clone(cfg.Aliases)
	return &Exporter{cfg}, nil
}

// Prepare validates the run and constructs an independent request.
func (e *Exporter) Prepare(r trace.Run) (*collector.ExportTraceServiceRequest, Result, error) {
	return convert(e.cfg, r)
}

func (e *Exporter) Send(ctx context.Context, req *collector.ExportTraceServiceRequest, out Result, headers http.Header, ack func(string, []byte) bool) (Result, error) {
	if proto.Size(req) > 4<<20 {
		return out, ErrSize
	}
	data, err := proto.Marshal(req)
	if err != nil {
		return out, ErrInput
	}
	reply, state, err := Post(ctx, e.cfg.Client, e.cfg.Endpoint, "application/x-protobuf", headers, data, 200)
	out.State = state
	if err != nil {
		return out, err
	}
	if ack != nil && ack(reply.Media, reply.Body) {
		return out, nil
	}
	if reply.Media != "application/x-protobuf" {
		out.State = Unknown
		return out, ErrResponse
	}
	var resp collector.ExportTraceServiceResponse
	if proto.Unmarshal(reply.Body, &resp) != nil || len(resp.ProtoReflect().GetUnknown()) != 0 {
		out.State = Unknown
		return out, ErrResponse
	}
	if p := resp.PartialSuccess; p != nil {
		switch {
		// A wrong wire type is retained as an unknown field and can leave
		// rejected_spans at its default zero. Apply the outer receipt policy here too.
		case len(p.ProtoReflect().GetUnknown()) != 0 || p.RejectedSpans < 0 || p.RejectedSpans > int64(out.Spans):
			out.State = Unknown
			return out, ErrResponse
		case p.RejectedSpans > 0:
			out.State = Partial
			if p.RejectedSpans == int64(out.Spans) {
				out.State = Rejected
			}
			out.RejectedSpans = p.RejectedSpans
			return out, ErrPartial
		case p.ErrorMessage != "":
			out.State = Warning
		}
	}
	return out, nil
}

type Reply struct {
	Code  int
	Media string
	Body  []byte
}

func Post(ctx context.Context, client *http.Client, endpoint, typ string, headers http.Header, data []byte, codes ...int) (Reply, State, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, NotAttempted, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.Jar = nil
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return Reply{}, NotAttempted, ErrConfig
	}
	req.GetBody = nil
	if headers != nil {
		req.Header = headers.Clone()
	}
	req.Header.Set("Content-Type", typ)
	resp, err := c.Do(req)
	if err != nil {
		return Reply{}, Unknown, transportError(ctx, err)
	}
	defer resp.Body.Close()
	if !slices.Contains(codes, resp.StatusCode) {
		state := Rejected
		if resp.StatusCode >= 500 || resp.StatusCode < 400 || resp.StatusCode == 408 {
			state = Unknown
		}
		return Reply{}, state, HTTPError(resp.StatusCode)
	}
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Reply{}, Unknown, transportError(ctx, err)
	}
	if len(b) > limit {
		return Reply{}, Unknown, ErrSize
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return Reply{}, Unknown, ErrResponse
	}
	return Reply{resp.StatusCode, media, b}, Accepted, nil
}

func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	return ErrTransport
}
