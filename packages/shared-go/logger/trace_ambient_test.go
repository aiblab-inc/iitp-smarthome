package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// capture: New() 와 동일 구성이되 출력 버퍼로 — ambient Handler 동작만 검증.
func captureLogger(buf *bytes.Buffer) *slog.Logger {
	base := slog.NewJSONHandler(buf, nil)
	return slog.New(&traceHandler{inner: base}).With("service", "test")
}

func TestAmbientTraceEmitted(t *testing.T) {
	var buf bytes.Buffer
	lg := captureLogger(&buf)
	ctx := ContextWithTrace(context.Background(), "req-1", "corr-1")
	lg.InfoContext(ctx, "hello")
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("json: %v (%s)", err, buf.String())
	}
	tr, ok := m["trace"].(map[string]any)
	if !ok {
		t.Fatalf("trace group missing: %s", buf.String())
	}
	if tr["request_id"] != "req-1" || tr["correlation_id"] != "corr-1" {
		t.Fatalf("trace ids wrong: %v", tr)
	}
	if m["service"] != "test" {
		t.Fatalf("service attr lost: %v", m["service"])
	}
}

func TestNoTraceWithoutContext(t *testing.T) {
	var buf bytes.Buffer
	lg := captureLogger(&buf)
	lg.Info("plain") // ctx 없음 → trace 미방출(백그라운드 로그)
	if strings.Contains(buf.String(), "\"trace\"") {
		t.Fatalf("unexpected trace in plain log: %s", buf.String())
	}
}

func TestEmptyContextNoTrace(t *testing.T) {
	var buf bytes.Buffer
	lg := captureLogger(&buf)
	lg.InfoContext(context.Background(), "no-trace-ctx") // traceKey 부재
	if strings.Contains(buf.String(), "\"trace\"") {
		t.Fatalf("unexpected trace: %s", buf.String())
	}
}
