package logger

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// LOG_LEVEL env controls the output floor; default + invalid → info (design/logging.md §1).
func TestLevelFromEnv(t *testing.T) {
	cases := map[string]slog.Level{
		"debug":   slog.LevelDebug,
		"DEBUG":   slog.LevelDebug,
		"info":    slog.LevelInfo,
		"warn":    slog.LevelWarn,
		"warning": slog.LevelWarn, // 별칭
		"error":   slog.LevelError,
		"":        slog.LevelInfo, // 미설정/빈값 → 기본
		"bogus":   slog.LevelInfo, // 미인식 → 기본
	}
	for in, want := range cases {
		t.Setenv("LOG_LEVEL", in)
		if got := levelFromEnv(); got != want {
			t.Errorf("LOG_LEVEL=%q: got %v want %v", in, got, want)
		}
	}
}

// A logger built at the env floor drops records below it (debug invisible at default info,
// visible at LOG_LEVEL=debug).
func TestNewRespectsLogLevelFloor(t *testing.T) {
	// 기본(info): debug 드롭
	t.Setenv("LOG_LEVEL", "")
	var buf bytes.Buffer
	lg := slog.New(&traceHandler{inner: slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: levelFromEnv()})})
	lg.Debug("should-be-dropped")
	lg.Info("should-appear")
	if strings.Contains(buf.String(), "should-be-dropped") {
		t.Errorf("debug record leaked at default info floor")
	}
	if !strings.Contains(buf.String(), "should-appear") {
		t.Errorf("info record missing at default floor")
	}

	// LOG_LEVEL=debug: debug 통과
	t.Setenv("LOG_LEVEL", "debug")
	buf.Reset()
	lg = slog.New(&traceHandler{inner: slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: levelFromEnv()})})
	lg.Debug("now-visible")
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &rec); err != nil || rec["msg"] != "now-visible" {
		t.Errorf("debug record not emitted at LOG_LEVEL=debug: %q", buf.String())
	}
}
