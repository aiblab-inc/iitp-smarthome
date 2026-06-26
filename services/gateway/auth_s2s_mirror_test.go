package main

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// GET 비동기 미러가 동시 PUT 의 fresh 미러를 stale 로 덮어쓰는 레이스 회귀 가드:
// updated_at 이 더 옛 미러는 skip 되어야 한다(단일 게이트웨이 in-proc lastMirrored 가드).
func TestMirrorToRedis_StaleOverwriteGuard(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	defer func() { GlobalRedis = nil }()

	c := NewAuthS2SClient("http://unused", "cid", "secret")
	ctx := context.Background()

	v2 := []byte(`{"profile_data":{"v":"new"},"updated_at":"2026-06-18T10:30:00Z"}`)
	v1 := []byte(`{"profile_data":{"v":"old"},"updated_at":"2026-06-18T09:00:00Z"}`)

	c.mirrorToRedis(GlobalRedis, "u1", v2) // 최신 먼저
	c.mirrorToRedis(GlobalRedis, "u1", v1) // 더 옛것 — skip 되어야

	got, _ := GlobalRedis.client.HGet(ctx, "omnihub:state:home:profiles", "u1").Result()
	if got != `{"v":"new"}` {
		t.Fatalf("stale overwrite not prevented: got %q, want {\"v\":\"new\"}", got)
	}

	// 더 최신은 정상 반영되어야
	v3 := []byte(`{"profile_data":{"v":"newest"},"updated_at":"2026-06-18T11:00:00Z"}`)
	c.mirrorToRedis(GlobalRedis, "u1", v3)
	got2, _ := GlobalRedis.client.HGet(ctx, "omnihub:state:home:profiles", "u1").Result()
	if got2 != `{"v":"newest"}` {
		t.Fatalf("newer mirror not applied: got %q, want {\"v\":\"newest\"}", got2)
	}
}

func TestProfileAtLeastAsNew(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"2026-06-18T10:30:00Z", "2026-06-18T09:00:00Z", true},  // 더 최신
		{"2026-06-18T09:00:00Z", "2026-06-18T10:30:00Z", false}, // 더 옛것
		{"2026-06-18T10:30:00Z", "2026-06-18T10:30:00Z", true},  // 동일
		{"garbage", "2026-06-18T10:30:00Z", true},               // 파싱 불가 → 보수적 허용
		{"2026-06-18T10:30:00Z", "garbage", true},               // 파싱 불가 → 보수적 허용
	}
	for _, tc := range cases {
		if got := profileAtLeastAsNew(tc.a, tc.b); got != tc.want {
			t.Errorf("profileAtLeastAsNew(%q,%q)=%v want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
