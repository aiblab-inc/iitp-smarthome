package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	paseto "aidanwoods.dev/go-paseto"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/relay"
)

// ── writer 인코딩(JSON_PER_FIELD·키 포맷) ──────────────────────────────────

func TestEncodeStateFields(t *testing.T) {
	st, _ := structpb.NewStruct(map[string]any{
		"temp": 21.5,
		"meta": map[string]any{"unit": "C"},
	})
	fields, err := encodeStateFields(st)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	// 각 top-level 필드는 JSON 인코딩(스칼라·중첩 모두).
	if string(fields["temp"].([]byte)) != "21.5" {
		t.Fatalf("temp = %s, want 21.5", fields["temp"])
	}
	if string(fields["meta"].([]byte)) != `{"unit":"C"}` {
		t.Fatalf("meta = %s", fields["meta"])
	}
	// nil/빈 → 빈 맵(DEL-only).
	if f, _ := encodeStateFields(nil); len(f) != 0 {
		t.Fatalf("nil state should yield empty fields, got %v", f)
	}
}

func TestStateKey(t *testing.T) {
	if got := stateKey("kma", "current"); got != "omnihub:state:ext:kma:current" {
		t.Fatalf("stateKey = %q", got)
	}
}

// ── rate limit ──────────────────────────────────────────────────────────────

func TestRateLimiterBurst(t *testing.T) {
	l := newRateLimiter(0, 2) // r=0(보충 없음), burst=2 → 2회 허용 후 거부
	for i := range 2 {
		if !l.allow("kma") {
			t.Fatalf("call %d should be allowed (burst=2)", i+1)
		}
	}
	if l.allow("kma") {
		t.Fatal("3rd should be denied")
	}
	// 다른 확장은 별도 버킷.
	if !l.allow("door") {
		t.Fatal("separate extension has own bucket")
	}
}

// ── charset 보안 경계(slot/type 가 Redis 키 prefix 탈출 차단) ──────────────

func TestPublishStateRejectsMaliciousSlot(t *testing.T) {
	s := &relayServer{payloadMax: 1 << 20, log: slog.Default()} // writer nil — 검증이 먼저 거부
	ctx := context.WithValue(context.Background(), ctxKeyName, "kma")
	empty, _ := structpb.NewStruct(map[string]any{"x": 1})
	for _, bad := range []string{"a:b", "../x", "a*", "UP", "a b", ""} {
		_, err := s.PublishState(ctx, &pb.PublishStateRequest{Slot: bad, State: empty})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("slot %q: code=%v, want InvalidArgument", bad, status.Code(err))
		}
	}
}

func TestPublishStateRejectsOversizePayload(t *testing.T) {
	s := &relayServer{payloadMax: 1, log: slog.Default()}
	ctx := context.WithValue(context.Background(), ctxKeyName, "kma")
	st, _ := structpb.NewStruct(map[string]any{"big": "xxxxxxxxxx"})
	_, err := s.PublishState(ctx, &pb.PublishStateRequest{Slot: "current", State: st})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversize: code=%v, want InvalidArgument", status.Code(err))
	}
}

// ── PASETO 검증 ──────────────────────────────────────────────────────────────

func signToken(t *testing.T, priv ed25519.PrivateKey, kid, iss, sub, aud string) string {
	t.Helper()
	sk, err := paseto.NewV4AsymmetricSecretKeyFromEd25519(priv)
	if err != nil {
		t.Fatalf("secret key: %v", err)
	}
	footer, _ := json.Marshal(map[string]string{"kid": kid})
	tok := paseto.NewToken()
	tok.SetIssuer(iss)
	tok.SetSubject(sub)
	tok.SetAudience(aud)
	tok.SetIssuedAt(time.Now().UTC())
	tok.SetFooter(footer)
	return tok.V4Sign(sk, nil)
}

func verifierWithKey(t *testing.T, kid string, pub ed25519.PublicKey) *Verifier {
	t.Helper()
	pk, err := paseto.NewV4AsymmetricPublicKeyFromEd25519(pub)
	if err != nil {
		t.Fatalf("public key: %v", err)
	}
	return &Verifier{
		log:        slog.Default(),
		keys:       map[string]paseto.V4AsymmetricPublicKey{kid: pk},
		lastReload: time.Now(), // 디바운스 — kid-miss 시 nil rdb Reload 회피
	}
}

func TestVerifyValidToken(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	v := verifierWithKey(t, "k1", pub)
	token := signToken(t, priv, "k1", "supervisor", "kma", "relay")

	name, err := v.Verify(context.Background(), token)
	if err != nil || name != "kma" {
		t.Fatalf("verify: name=%q err=%v, want kma/nil", name, err)
	}
}

func TestVerifyRejectsWrongAudience(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	v := verifierWithKey(t, "k1", pub)
	token := signToken(t, priv, "k1", "supervisor", "kma", "attacker") // aud=attacker
	if _, err := v.Verify(context.Background(), token); err == nil {
		t.Fatal("expected rejection for wrong audience")
	}
}

func TestVerifyRejectsForeignKey(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	_, foreignPriv, _ := ed25519.GenerateKey(nil) // 다른 개인키로 서명 = 위조
	v := verifierWithKey(t, "k1", pub)
	token := signToken(t, foreignPriv, "k1", "supervisor", "kma", "relay")
	if _, err := v.Verify(context.Background(), token); err == nil {
		t.Fatal("expected rejection for token signed by foreign key")
	}
}

func TestVerifyKidMissFailClosed(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	v := verifierWithKey(t, "k1", pub)
	token := signToken(t, priv, "k2", "supervisor", "kma", "relay") // kid=k2 미보유
	if _, err := v.Verify(context.Background(), token); err != ErrNoKey {
		t.Fatalf("kid-miss: err=%v, want ErrNoKey", err)
	}
}

// getCounter — signingKeyRedisKey 에 대한 GET 명령을 세는 go-redis 훅(테스트 전용, 프로덕션 무변경).
type getCounter struct {
	key string
	n   atomic.Int64
}

func (h *getCounter) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *getCounter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "get" && len(cmd.Args()) > 1 {
			if k, ok := cmd.Args()[1].(string); ok && k == h.key {
				h.n.Add(1)
			}
		}
		return next(ctx, cmd)
	}
}
func (h *getCounter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// TestMaybeReloadDebounceAtomic 은 kid-miss 디바운스의 원자성을 검증한다. 디바운스는 pre-auth 라
// service_name 별 레이트리밋이 불가 → 위조 kid 폭주가 Redis 읽기로 증폭되는 걸 막는 유일 방어다.
// 구 RLock→Unlock→Reload 는 다수 goroutine 이 같은 stale lastReload 를 읽고 모두 통과하는 TOCTOU 라
// 디바운스가 무력화됐다(폭주 = N Redis GET). 한 디바운스 창에서 동시 호출이 정확히 1회만 읽어야 한다.
// 수정 전엔 ~N GET 으로 실패, 수정 후엔 1 GET 으로 통과.
func TestMaybeReloadDebounceAtomic(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	defer mr.Close()

	pub, _, _ := ed25519.GenerateKey(nil)
	pkJSON, _ := json.Marshal(publishedKey{Kid: "k1", Pubkey: hex.EncodeToString(pub)})
	mr.Set(signingKeyRedisKey, string(pkJSON))

	counter := &getCounter{key: signingKeyRedisKey}
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	rdb.AddHook(counter)

	v := NewVerifier(rdb, slog.Default())
	v.lastReload = time.Time{} // 영점 = 매우 stale → 첫 호출은 반드시 reload

	const N = 50
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range N {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // 동시 방출
			v.maybeReload(context.Background())
		}()
	}
	close(start)
	wg.Wait()

	if got := counter.n.Load(); got != 1 {
		t.Fatalf("동시 maybeReload(디바운스 창 1개): Redis GET %d회, want 1 (디바운스 원자성)", got)
	}
}
