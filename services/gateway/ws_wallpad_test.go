package main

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

// TestLooksLikeJWT verifies the in-band WS token discriminator (auth.md §2.1 ④):
// a compact JWS (client token) has exactly two dots; an OTT UUID has none.
func TestLooksLikeJWT(t *testing.T) {
	cases := []struct {
		name  string
		token string
		want  bool
	}{
		{"client JWT", "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.sig", true},
		{"OTT UUID", "550e8400-e29b-41d4-a716-446655440000", false},
		{"empty", "", false},
		{"one dot", "a.b", false},
		{"opaque", "abcdef123456", false},
	}
	for _, c := range cases {
		if got := looksLikeJWT(c.token); got != c.want {
			t.Errorf("%s: looksLikeJWT(%q)=%v, want %v", c.name, c.token, got, c.want)
		}
	}
}

// --- JWKS test harness (mirrors packages/shared-go/auth_s2s/verify_test.go) ---

const wpTestKid = "auth-service-key-1"

func wpJWKS(pub *rsa.PublicKey, kid string) string {
	n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
	return fmt.Sprintf(`{"keys":[{"kty":"RSA","alg":"RS256","use":"sig","kid":%q,"n":%q,"e":%q}]}`, kid, n, e)
}

// wpAuthServer serves the JWKS document so the SDK's keyfunc can verify minted tokens.
func wpAuthServer(t *testing.T, pub *rsa.PublicKey) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/.well-known/jwks.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(wpJWKS(pub, wpTestKid)))
			return
		}
		http.NotFound(w, r)
	}))
}

// mintClientToken mints a §5-conformant ServiceAccessToken for the given client_id.
func mintClientToken(t *testing.T, key *rsa.PrivateKey, clientID string) string {
	t.Helper()
	now := time.Now()
	claims := jwt.MapClaims{
		"iss":       "urn:aiblab:auth",     // JWTIssuer
		"aud":       "urn:aiblab:internal", // JWTInternalAudience
		"sub":       "client-uuid-1",
		"client_id": clientID,
		"typ":       "ServiceAccessToken",
		"role":      "SERVICE",
		"iat":       now.Unix(),
		"exp":       now.Add(time.Hour).Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = wpTestKid
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return s
}

// TestResolveWSToken_WallpadDeviceSession verifies the ④[B] branch: a valid wallpad client
// token resolves to an omnihub:resident device session (isWallpad, user=null, scope 합성).
func TestResolveWSToken_WallpadDeviceSession(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	srv := wpAuthServer(t, &key.PublicKey)
	defer srv.Close()

	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	server := &GatewayServer{s2sClient: NewAuthS2SClient(srv.URL, "gateway-s2s", "secret")}

	sess, err := server.resolveWSToken(context.Background(), mintClientToken(t, key, "wallpad-s2s"))
	if err != nil {
		t.Fatalf("resolveWSToken([B] wallpad): %v", err)
	}
	if !sess.isWallpad {
		t.Errorf("expected isWallpad=true for wallpad client token")
	}
	if len(sess.scopes) != 1 || sess.scopes[0] != "omnihub:resident" {
		t.Errorf("expected synthesized [omnihub:resident], got %v", sess.scopes)
	}
	if sess.id != "wallpad-s2s" {
		t.Errorf("expected device id=client_id (wallpad-s2s), got %q", sess.id)
	}
	if sess.name != "" {
		t.Errorf("expected user=null (empty name) for device session, got %q", sess.name)
	}
}

// TestResolveWSToken_NonWallpadRejected verifies fail-closed: a valid SERVICE token from a
// non-wallpad client is rejected on the WS path (only the wallpad maps to a device session).
func TestResolveWSToken_NonWallpadRejected(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	srv := wpAuthServer(t, &key.PublicKey)
	defer srv.Close()

	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	server := &GatewayServer{s2sClient: NewAuthS2SClient(srv.URL, "gateway-s2s", "secret")}

	if _, err := server.resolveWSToken(context.Background(), mintClientToken(t, key, "ext-service-s2s")); err == nil {
		t.Fatal("expected non-wallpad SERVICE token to be rejected on WS")
	}
}

// TestResolveWSToken_ForgedClientTokenRejected verifies a client token signed by a foreign
// key (not in the JWKS) is rejected — the local §5 verification is load-bearing.
func TestResolveWSToken_ForgedClientTokenRejected(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	srv := wpAuthServer(t, &key.PublicKey) // JWKS publishes `key`
	defer srv.Close()

	attacker, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}

	GlobalConfig = &Config{MockAuth: false, WallpadS2SClientID: "wallpad-s2s"}
	server := &GatewayServer{s2sClient: NewAuthS2SClient(srv.URL, "gateway-s2s", "secret")}

	// signed by attacker under the published kid → bad signature → reject
	forged := mintClientToken(t, attacker, "wallpad-s2s")
	if _, err := server.resolveWSToken(context.Background(), forged); err == nil {
		t.Fatal("expected forged-signature wallpad token to be rejected")
	}
}
