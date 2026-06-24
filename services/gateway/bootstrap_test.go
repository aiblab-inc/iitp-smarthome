package main

import (
	"context"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// L5 — 재미러(BootstrapProfiles)가 messenger_routing 투영을 누락하던 회귀 가드.
//
// omnihub-redis(ephemeral) 재시작 시 reMirrorAll → BootstrapProfiles 가 profiles 캐시는
// 복구했지만 messenger_routing 투영은 빠뜨려, 텔레그램/디스코드 역색인이 다음 프로필 PUT
// 까지 비어 라우팅이 깨졌다(D27 L5, L1/L4 와 동일 "재미러가 파생 투영 누락" 클래스).
// 수정: mirrorProfileToPipe 가 mirrorToRedis 와 동형으로 profiles + messenger_routing 을
// 함께 투영하고 BootstrapProfiles 가 이를 경유한다.
func TestMirrorProfileToPipe_ProjectsMessengerRouting(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	ctx := context.Background()

	pipe := GlobalRedis.client.Pipeline()
	pd := []byte(`{"accounts":{"telegram":"8999559820"},"role_in_family":"parent"}`)
	mirrorProfileToPipe(ctx, pipe, "dad-id", pd)
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatalf("pipe exec: %v", err)
	}

	if got := mr.HGet("omnihub:state:home:profiles", "dad-id"); got == "" {
		t.Error("profiles 미러 누락")
	}
	routing := mr.HGet("omnihub:state:home:messenger_routing", "dad-id")
	if routing == "" {
		t.Fatal("messenger_routing 투영 누락 (L5)")
	}
	if !strings.Contains(routing, "8999559820") {
		t.Errorf("messenger_routing 에 telegram 미포함: %s", routing)
	}
}

// 계정·quiet 정보 없는 프로필은 messenger_routing 투영을 만들지 않는다(projectMessengerRouting 정책).
func TestMirrorProfileToPipe_NoAccountsNoRouting(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()
	GlobalRedis = &RedisService{client: redis.NewClient(&redis.Options{Addr: mr.Addr()})}
	ctx := context.Background()

	pipe := GlobalRedis.client.Pipeline()
	mirrorProfileToPipe(ctx, pipe, "u2", []byte(`{"role_in_family":"child"}`))
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatalf("pipe exec: %v", err)
	}
	if mr.Exists("omnihub:state:home:messenger_routing") {
		t.Error("계정 없는데 messenger_routing 생성됨")
	}
	if got := mr.HGet("omnihub:state:home:profiles", "u2"); got == "" {
		t.Error("profiles 미러는 있어야 함")
	}
}
