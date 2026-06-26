package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	paseto "aidanwoods.dev/go-paseto"
	"github.com/redis/go-redis/v9"
)

// signingKeyRedisKey — Supervisor 가 공개키를 발행하는 위치(redis-keys §8, JSON {kid, pubkey hex}).
const signingKeyRedisKey = "omnihub:sys:supervisor:signing_key"

// reloadDebounce — kid-miss 재읽기 최소 간격(전역). pre-auth 라 service_name 별 레이트리밋 불가 →
// 위조 kid 폭주가 Redis 읽기로 증폭되지 않도록 디바운스가 유일 방어(advisor #1).
const reloadDebounce = 1 * time.Second

// ErrNoKey — 검증 키 부재(fail-closed). ErrBadToken — 서명·클레임·kid 불일치.
var (
	ErrNoKey    = errors.New("no signing key available (fail-closed)")
	ErrBadToken = errors.New("token verification failed")
)

// Verifier — Supervisor 공개키로 확장 신원토큰(PASETO v4.public)을 검증한다. issuer≠verifier 권한격리:
// relay 는 검증만(개인키 없음, 위조 불가). 키 부재 시 fail-closed.
type Verifier struct {
	rdb *redis.Client
	log *slog.Logger

	mu         sync.RWMutex
	keys       map[string]paseto.V4AsymmetricPublicKey // kid → 공개키
	lastReload time.Time
}

func NewVerifier(rdb *redis.Client, log *slog.Logger) *Verifier {
	return &Verifier{rdb: rdb, log: log, keys: map[string]paseto.V4AsymmetricPublicKey{}}
}

// publishedKey — sys:supervisor:signing_key 봉투(Supervisor signing.go 와 동형).
type publishedKey struct {
	Kid    string `json:"kid"`
	Pubkey string `json:"pubkey"` // hex(ed25519 public key 32B)
}

// Reload 는 sys:supervisor:signing_key 를 직독해 키 맵을 교체한다(부팅·X2 재연결·kid-miss). 단일 키 발행
// 형식({kid,pubkey})을 읽는다. (회전 overlap = 키셋 발행 필요 — §5 미해결, relay 는 현행 키만 보유.)
func (v *Verifier) Reload(ctx context.Context) error {
	raw, err := v.rdb.Get(ctx, signingKeyRedisKey).Result()
	if errors.Is(err, redis.Nil) {
		return ErrNoKey
	}
	if err != nil {
		return fmt.Errorf("read signing key: %w", err)
	}
	var pk publishedKey
	if err := json.Unmarshal([]byte(raw), &pk); err != nil {
		return fmt.Errorf("parse signing key: %w", err)
	}
	pubBytes, err := hex.DecodeString(pk.Pubkey)
	if err != nil {
		return fmt.Errorf("decode pubkey hex: %w", err)
	}
	pub, err := paseto.NewV4AsymmetricPublicKeyFromBytes(pubBytes)
	if err != nil {
		return fmt.Errorf("build paseto public key: %w", err)
	}
	v.mu.Lock()
	v.keys = map[string]paseto.V4AsymmetricPublicKey{pk.Kid: pub}
	v.lastReload = time.Now()
	v.mu.Unlock()
	v.log.Info("signing key loaded", "kid", pk.Kid)
	return nil
}

// ReloadAsync 는 OnConnect(X2)에서 호출 — Redis I/O 를 OnConnect 동기 경로 밖 goroutine 으로.
func (v *Verifier) ReloadAsync(ctx context.Context) {
	go func() {
		if err := v.Reload(ctx); err != nil {
			v.log.Warn("signing key reload failed", "err", err)
		}
	}()
}

// Verify 는 토큰을 검증하고 canonical service_name(sub)을 반환한다. kid-miss 시 디바운스 재읽기로 자가 치유
// (부팅 경쟁·신규 회전 키 픽업). 클레임 규칙: iss=supervisor·aud=relay. exp 없음 → 만료검사 비활성 파서.
func (v *Verifier) Verify(ctx context.Context, token string) (string, error) {
	kid, err := footerKid(token)
	if err != nil {
		return "", ErrBadToken
	}

	pub, ok := v.lookup(kid)
	if !ok {
		// kid-miss → 디바운스 재읽기(부팅 경쟁/회전). 여전히 없으면 거부.
		v.maybeReload(ctx)
		if pub, ok = v.lookup(kid); !ok {
			return "", ErrNoKey
		}
	}

	parser := paseto.NewParserWithoutExpiryCheck() // 토큰에 exp 없음(§5 최소 클레임)
	parser.AddRule(paseto.IssuedBy("supervisor"))
	parser.AddRule(paseto.ForAudience("relay"))
	t, err := parser.ParseV4Public(pub, token, nil)
	if err != nil {
		return "", ErrBadToken
	}
	sub, err := t.GetSubject()
	if err != nil || sub == "" {
		return "", ErrBadToken
	}
	return sub, nil
}

func (v *Verifier) lookup(kid string) (paseto.V4AsymmetricPublicKey, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	pub, ok := v.keys[kid]
	return pub, ok
}

// maybeReload 는 디바운스(reloadDebounce) 내 중복 재읽기를 막는다(위조 kid 폭주 → Redis 증폭 차단).
// check 와 슬롯 선점(lastReload 갱신)을 동일 배타락 안에서 원자로 수행한다 — 구 RLock→Unlock→Reload 간극은
// 다수 goroutine 이 같은 stale lastReload 를 읽고 모두 Reload 로 통과하는 TOCTOU 라 디바운스(유일 pre-auth
// 방어)가 무력화됐다. 선점 후엔 Reload 가 락 밖에서 돌아 Verify 의 RLock(lookup)을 막지 않는다.
// 실패해도 lastReload 는 갱신된 채 유지 → 실패 폭주도 1초 디바운스(방어 일관, 구코드는 실패 시 미갱신).
func (v *Verifier) maybeReload(ctx context.Context) {
	v.mu.Lock()
	if time.Since(v.lastReload) < reloadDebounce {
		v.mu.Unlock()
		return
	}
	v.lastReload = time.Now() // 슬롯 선점 — 동시 호출은 이 시점부터 디바운스됨
	v.mu.Unlock()
	if err := v.Reload(ctx); err != nil {
		v.log.Warn("kid-miss reload failed", "err", err)
	}
}

// footerKid 는 검증 전에 footer 의 kid 를 읽는다(키 선택용 — UnsafeParseFooter 는 서명검증과 무관).
func footerKid(token string) (string, error) {
	parser := paseto.NewParserWithoutExpiryCheck()
	raw, err := parser.UnsafeParseFooter(paseto.V4Public, token)
	if err != nil {
		return "", err
	}
	var f struct {
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.Kid == "" {
		return "", fmt.Errorf("no kid in footer")
	}
	return f.Kid, nil
}
