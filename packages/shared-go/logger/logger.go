package logger

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"
)

type contextKey string

const traceKey contextKey = "omnihub_trace"

// TraceContext holds the dual trace IDs propagated from Tyk Gateway via gRPC metadata.
type TraceContext struct {
	RequestID     string // x-request-id  (Tyk-issued, per WebSocket upgrade)
	CorrelationID string // x-correlation-id (browser SDK session, pass-through)
}

// traceHandler is an ambient slog.Handler (X5, ipc-contracts §8.5): on every log call
// carrying a context, it extracts the trace IDs stored by ContextWithTrace and emits them
// under the "trace" group — so InfoContext/ErrorContext auto-emit trace with zero manual
// threading. Plain Info/Error (no ctx) stay trace-less (background/startup logs).
type traceHandler struct {
	inner slog.Handler
}

func (h *traceHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h *traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if tc, ok := ctx.Value(traceKey).(TraceContext); ok {
		r.AddAttrs(slog.Group("trace",
			slog.String("request_id", tc.RequestID),
			slog.String("correlation_id", tc.CorrelationID)))
	}
	return h.inner.Handle(ctx, r)
}

func (h *traceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &traceHandler{inner: h.inner.WithAttrs(attrs)}
}

func (h *traceHandler) WithGroup(name string) slog.Handler {
	return &traceHandler{inner: h.inner.WithGroup(name)}
}

// levelFromEnv resolves the output floor from LOG_LEVEL (design/logging.md §1).
// Accepted (case-insensitive): debug/info/warn(=warning)/error. Unset or unrecognized → info.
func levelFromEnv() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LOG_LEVEL"))) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default: // "info", 미설정, 미인식
		return slog.LevelInfo
	}
}

// New returns a JSON logger with the service name pre-bound.
// Field names follow the OmniHub log spec: ts, level, service, trace.*, msg.
// Output floor = LOG_LEVEL env (default info).
func New(service string) *slog.Logger {
	base := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: levelFromEnv(),
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				a.Key = "ts"
				a.Value = slog.StringValue(a.Value.Time().UTC().Format(time.RFC3339Nano))
			}
			return a
		},
	})
	return slog.New(&traceHandler{inner: base}).With("service", service)
}

// WithTrace returns a child logger with trace IDs bound under the "trace" group.
func WithTrace(log *slog.Logger, reqID, corrID string) *slog.Logger {
	return log.With(slog.Group("trace",
		slog.String("request_id", reqID),
		slog.String("correlation_id", corrID),
	))
}

// ContextWithTrace stores trace IDs in a context for later retrieval.
func ContextWithTrace(ctx context.Context, reqID, corrID string) context.Context {
	return context.WithValue(ctx, traceKey, TraceContext{RequestID: reqID, CorrelationID: corrID})
}

// FromContext returns a logger with trace IDs extracted from ctx, if present.
func FromContext(ctx context.Context, log *slog.Logger) *slog.Logger {
	if tc, ok := ctx.Value(traceKey).(TraceContext); ok {
		return WithTrace(log, tc.RequestID, tc.CorrelationID)
	}
	return log
}

// TraceFromContext extracts the dual trace IDs stored by ContextWithTrace.
// Returns ok=false when no trace context is present. This is the canonical,
// type-safe source for trace relay (e.g. S2S outbound header injection) — callers
// must not depend on stringly-typed context keys.
func TraceFromContext(ctx context.Context) (TraceContext, bool) {
	tc, ok := ctx.Value(traceKey).(TraceContext)
	return tc, ok
}
