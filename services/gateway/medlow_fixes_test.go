package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// parseRedisValue 회귀 — 문자열 attr 는 raw 그대로 전달(과거 nil 반환은 sync 스냅샷에서만 string 을
// null 로 떨궈 live 경로 AttributeChangedEvent_StringVal 와 불일치했다).
func TestParseRedisValue(t *testing.T) {
	cases := []struct {
		raw  string
		want any
	}{
		{"true", int32(1)},
		{"false", int32(0)},
		{"42", int32(42)},
		{"3.14", 3.14},
		{"hello", "hello"}, // 문자열 → raw (과거 nil 버그)
		{"firmware-1.2.3", "firmware-1.2.3"},
		{"", ""},
	}
	for _, c := range cases {
		if got := parseRedisValue(c.raw); got != c.want {
			t.Errorf("parseRedisValue(%q) = %v (%T), want %v (%T)", c.raw, got, got, c.want, c.want)
		}
	}
}

// UpdateSpaceTx 회귀 — 없는 space PUT 은 ErrSpaceNotFound(핸들러 404). 과거엔 RowsAffected 미확인으로
// commit 성공 → 200 silent no-op 였다.
func TestUpdateSpaceTx_NotFound(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "omnihub_space_test_*")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	defer os.RemoveAll(tempDir)
	GlobalConfig = &Config{DBPath: filepath.Join(tempDir, "gw.db")}
	db, err := InitDatabase()
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	defer db.Close()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	defer func() { GlobalRedis = nil }()
	ctx := context.Background()

	if err := UpdateSpaceTx(ctx, db, "ghost-space", "New Name"); !errors.Is(err, ErrSpaceNotFound) {
		t.Fatalf("UpdateSpaceTx(없는 space) = %v, want ErrSpaceNotFound", err)
	}

	if err := CreateSpaceTx(ctx, db, "s-1", "Living"); err != nil {
		t.Fatalf("CreateSpaceTx: %v", err)
	}
	if err := UpdateSpaceTx(ctx, db, "s-1", "Living Room"); err != nil {
		t.Fatalf("UpdateSpaceTx(존재 space) = %v, want nil", err)
	}
}
