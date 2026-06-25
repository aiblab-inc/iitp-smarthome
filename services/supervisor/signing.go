package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	paseto "aidanwoods.dev/go-paseto"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// 확장 신원토큰(OMNIHUB_EXT_TOKEN) 서명 — 비대칭 Ed25519(extension-lifecycle §5).
// 발급=Supervisor 개인키 / 검증=relay 공개키. issuer≠verifier 권한격리(relay 침해 시에도 위조 불가).
// 봉투 포맷 = PASETO v4.public(확정 — alg-confusion 구조적 차단, §5).

// signingKeyRedisKey — relay 가 부트스트랩 직독하는 공개키 발행 위치(redis-keys §8, JSON {kid,pubkey}).
const signingKeyRedisKey = "omnihub:sys:supervisor:signing_key"

// publishedKey — Redis 에 발행하는 공개키 봉투. pubkey = Ed25519 공개키 hex(32바이트).
type publishedKey struct {
	Kid    string `json:"kid"`
	Pubkey string `json:"pubkey"` // hex(ed25519 public key)
}

// Signer — 현행 Ed25519 발급키 보유. private 은 메모리·supervisor.db 에만 존재(밖으로 안 나감).
type Signer struct {
	kid  string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	log  *slog.Logger
}

// BootstrapSigner 는 최초 기동 시 키쌍을 자가생성하거나 기존 현행키를 로드하고,
// 공개키를 Redis 에 발행한다(부트스트랩·X2 재발행 공통 경로). 키 부재 시 relay 는 fail-closed.
func BootstrapSigner(ctx context.Context, store *Store, rdb *redis.Client, log *slog.Logger) (*Signer, error) {
	cur, err := store.CurrentSigningKey()
	switch {
	case errors.Is(err, ErrNotFound):
		// 최초 기동 — 키쌍 자가생성.
		pub, priv, gerr := ed25519.GenerateKey(nil)
		if gerr != nil {
			return nil, fmt.Errorf("generate ed25519 key: %w", gerr)
		}
		kid := uuid.NewString()
		if serr := store.InsertCurrentKey(SigningKey{
			Kid: kid, PrivateKey: priv, PublicKey: pub,
		}); serr != nil {
			return nil, fmt.Errorf("persist signing key: %w", serr)
		}
		log.Info("generated new Ed25519 signing key", "kid", kid, "event", "signer.key_generated")
		cur = &SigningKey{Kid: kid, PrivateKey: priv, PublicKey: pub}
	case err != nil:
		return nil, fmt.Errorf("load current signing key: %w", err)
	default:
		log.Info("loaded existing Ed25519 signing key", "kid", cur.Kid)
	}

	s := &Signer{
		kid:  cur.Kid,
		priv: ed25519.PrivateKey(cur.PrivateKey),
		pub:  ed25519.PublicKey(cur.PublicKey),
		log:  log,
	}
	if err := s.PublishPublicKey(ctx, rdb); err != nil {
		return nil, fmt.Errorf("publish public key: %w", err)
	}
	return s, nil
}

// PublishPublicKey 는 현행 공개키를 sys:supervisor:signing_key 에 발행한다(단독 writer).
// 부트스트랩 + X2 재연결 재미러 양쪽에서 호출(redis-keys §11.6).
func (s *Signer) PublishPublicKey(ctx context.Context, rdb *redis.Client) error {
	payload, err := json.Marshal(publishedKey{
		Kid:    s.kid,
		Pubkey: hex.EncodeToString(s.pub),
	})
	if err != nil {
		return err
	}
	if err := rdb.Set(ctx, signingKeyRedisKey, payload, 0).Err(); err != nil {
		return err
	}
	s.log.Info("published Ed25519 public key", "kid", s.kid, "redis_key", signingKeyRedisKey, "event", "signer.key_published")
	return nil
}

// Kid 는 현행 발급키 식별자를 반환한다.
func (s *Signer) Kid() string { return s.kid }

// IssueToken 은 확장 신원토큰(OMNIHUB_EXT_TOKEN)을 발급한다 — PASETO v4.public(Ed25519, §5).
// 클레임 최소(iss=supervisor·sub=canonical service_name·aud=relay·iat) + footer kid. **exp 없음**:
// 토큰은 컨테이너 생성 시 1회 주입(refresh 채널 없음)이라 수명=컨테이너 수명, 폐기=키 회전+재생성(§5).
// sub 가 relay 의 Redis 키 prefix 권위(`ext:{name}`)이므로 canonical name 을 그대로 싣는다.
func (s *Signer) IssueToken(serviceName string) (string, error) {
	sk, err := paseto.NewV4AsymmetricSecretKeyFromEd25519(s.priv)
	if err != nil {
		return "", fmt.Errorf("build paseto signing key: %w", err)
	}
	footer, err := json.Marshal(map[string]string{"kid": s.kid}) // {kid} — relay 가 footer 로 키 선택
	if err != nil {
		return "", err
	}
	t := paseto.NewToken()
	t.SetIssuer("supervisor")
	t.SetSubject(serviceName)
	t.SetAudience("relay")
	t.SetIssuedAt(time.Now().UTC())
	t.SetFooter(footer)
	return t.V4Sign(sk, nil), nil
}
