package auth_s2s

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testServiceKid = "auth-service-key-1"

// jwksJSON renders a single-key JWKS document for an RSA public key (RS256/sig).
func jwksJSON(pub *rsa.PublicKey, kid string) string {
	n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
	return fmt.Sprintf(`{"keys":[{"kty":"RSA","alg":"RS256","use":"sig","kid":%q,"n":%q,"e":%q}]}`, kid, n, e)
}

func jwksServer(t *testing.T, pub *rsa.PublicKey, kid string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == jwksPath {
			writeJSON(w, 200, jwksJSON(pub, kid))
			return
		}
		http.NotFound(w, r)
	}))
}

// validServiceClaims is a §5-conformant (non-expired) service-token claim set.
func validServiceClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss":       serviceTokenIssuer,
		"aud":       serviceTokenAudience,
		"sub":       "client-uuid-1",
		"client_id": "wallpad-s2s",
		"typ":       TokenTypeServiceAccess,
		"role":      serviceRole,
		"iat":       now.Unix(),
		"exp":       now.Add(time.Hour).Unix(),
	}
}

func mintRS256(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return s
}

// newVerifyHarness wires a JWKS server + an auth_s2s client pointed at it.
func newVerifyHarness(t *testing.T) (*rsa.PrivateKey, *AuthS2sClient, func()) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	srv := jwksServer(t, &key.PublicKey, testServiceKid)
	c := NewClient(srv.URL, "cid", "secret")
	return key, c, srv.Close
}

// TestVerifyServiceTokenValid is the §5 happy path: a correctly signed token with the
// right iss/aud/typ/role verifies and yields its identity claims.
func TestVerifyServiceTokenValid(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()

	claims, err := c.VerifyServiceToken(context.Background(), mintRS256(t, key, testServiceKid, validServiceClaims()))
	if err != nil {
		t.Fatalf("VerifyServiceToken: %v", err)
	}
	if claims.ClientID != "wallpad-s2s" || claims.Typ != TokenTypeServiceAccess || claims.Role != serviceRole {
		t.Errorf("unexpected claims: %+v", claims)
	}
	if claims.Subject != "client-uuid-1" {
		t.Errorf("sub not extracted: %+v", claims)
	}
}

// TestVerifyServiceTokenWrongIssuer asserts §5④ iss enforcement.
func TestVerifyServiceTokenWrongIssuer(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()
	cl := validServiceClaims()
	cl["iss"] = "urn:aiblab:evil"
	if _, err := c.VerifyServiceToken(context.Background(), mintRS256(t, key, testServiceKid, cl)); err == nil {
		t.Fatal("expected wrong-issuer token to be rejected")
	}
}

// TestVerifyServiceTokenWrongAudience asserts §5④ aud enforcement (user-aud rejected).
func TestVerifyServiceTokenWrongAudience(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()
	cl := validServiceClaims()
	cl["aud"] = "myauthclient" // user-token audience
	if _, err := c.VerifyServiceToken(context.Background(), mintRS256(t, key, testServiceKid, cl)); err == nil {
		t.Fatal("expected user-audience token to be rejected on the service path")
	}
}

// TestVerifyServiceTokenExpired asserts §5④ exp enforcement (beyond the 30s leeway).
func TestVerifyServiceTokenExpired(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()
	cl := validServiceClaims()
	cl["exp"] = time.Now().Add(-2 * time.Hour).Unix()
	if _, err := c.VerifyServiceToken(context.Background(), mintRS256(t, key, testServiceKid, cl)); err == nil {
		t.Fatal("expected expired token to be rejected")
	}
}

// TestVerifyServiceTokenAlgConfusion is the load-bearing security test: §5② pins RS256,
// so a token claiming alg=none or HS256 must be rejected (never HMAC-verified with the
// RSA public key, never accepted unsigned).
func TestVerifyServiceTokenAlgConfusion(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()

	// alg=none
	noneTok := jwt.NewWithClaims(jwt.SigningMethodNone, validServiceClaims())
	noneTok.Header["kid"] = testServiceKid
	noneStr, _ := noneTok.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := c.VerifyServiceToken(context.Background(), noneStr); err == nil {
		t.Error("alg=none must be rejected")
	}

	// alg=HS256 (attacker tries the RSA public key as an HMAC secret)
	hsTok := jwt.NewWithClaims(jwt.SigningMethodHS256, validServiceClaims())
	hsTok.Header["kid"] = testServiceKid
	hsStr, _ := hsTok.SignedString([]byte("public-key-as-hmac-secret"))
	if _, err := c.VerifyServiceToken(context.Background(), hsStr); err == nil {
		t.Error("alg=HS256 must be rejected (alg pinned to RS256)")
	}
	_ = key
}

// TestVerifyServiceTokenRejectsUserTyp asserts §5⑤ typ enforcement: a user access token
// (typ=UserAccessToken) is rejected so apps cannot present one on the service path.
func TestVerifyServiceTokenRejectsUserTyp(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()
	cl := validServiceClaims()
	cl["typ"] = "UserAccessToken"
	if _, err := c.VerifyServiceToken(context.Background(), mintRS256(t, key, testServiceKid, cl)); err == nil {
		t.Fatal("expected user-typ token to be rejected")
	}
}

// TestVerifyServiceTokenRejectsNonServiceRole asserts §5⑤ role enforcement.
func TestVerifyServiceTokenRejectsNonServiceRole(t *testing.T) {
	key, c, done := newVerifyHarness(t)
	defer done()
	cl := validServiceClaims()
	cl["role"] = "USER"
	if _, err := c.VerifyServiceToken(context.Background(), mintRS256(t, key, testServiceKid, cl)); err == nil {
		t.Fatal("expected non-SERVICE role token to be rejected")
	}
}

// TestVerifyServiceTokenUnknownKid asserts §5② fail-closed on an unknown kid: a token
// whose kid is not in the JWKS (e.g. rotated away) is rejected even though it is otherwise
// valid and correctly signed by the real key.
func TestVerifyServiceTokenUnknownKid(t *testing.T) {
	key, c, done := newVerifyHarness(t) // JWKS publishes only testServiceKid
	defer done()
	tok := mintRS256(t, key, "rotated-away-kid", validServiceClaims())
	if _, err := c.VerifyServiceToken(context.Background(), tok); err == nil {
		t.Fatal("expected token with unknown kid to be rejected")
	}
}

// TestVerifyServiceTokenJWKSUnavailable asserts §5② fail-closed when the JWKS cannot be
// fetched (auth-server down / 404): verification rejects and does NOT hang.
func TestVerifyServiceTokenJWKSUnavailable(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r) // JWKS endpoint unavailable
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "cid", "secret")
	tok := mintRS256(t, key, testServiceKid, validServiceClaims())

	resultCh := make(chan error, 1)
	go func() {
		_, verr := c.VerifyServiceToken(context.Background(), tok)
		resultCh <- verr
	}()
	select {
	case verr := <-resultCh:
		if verr == nil {
			t.Fatal("expected rejection when JWKS is unavailable")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("VerifyServiceToken hung when JWKS unavailable (fetch not time-bounded)")
	}
}

// TestVerifyServiceTokenBadSignature asserts §5③: a token signed by a DIFFERENT key
// (forgery) under the published kid is rejected.
func TestVerifyServiceTokenBadSignature(t *testing.T) {
	_, c, done := newVerifyHarness(t) // harness publishes the real key
	defer done()
	attacker, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	forged := mintRS256(t, attacker, testServiceKid, validServiceClaims()) // signed by attacker, real kid
	if _, err := c.VerifyServiceToken(context.Background(), forged); err == nil {
		t.Fatal("expected forged-signature token to be rejected")
	}
}
