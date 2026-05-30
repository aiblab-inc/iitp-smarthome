package logger

import (
	"context"
	"log/slog"
	"os"
	"time"
)

type contextKey string

const traceKey contextKey = "omnihub_trace"

// TraceContext holds the dual trace IDs propagated from Tyk Gateway via gRPC metadata.
type TraceContext struct {
	RequestID     string // x-request-id  (Tyk-issued, per WebSocket upgrade)
	CorrelationID string // x-correlation-id (browser SDK session, pass-through)
}

// New returns a JSON logger with the service name pre-bound.
// Field names follow the OmniHub log spec: ts, level, service, trace.*, msg.
func New(service string) *slog.Logger {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				a.Key = "ts"
				a.Value = slog.StringValue(a.Value.Time().UTC().Format(time.RFC3339Nano))
			}
			return a
		},
	})
	return slog.New(h).With("service", service)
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
