package auth_s2s

import (
	"context"
	"fmt"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
)

// Inbound service-token local verification (s2s_manual_integration_guide §5).
//
// On gateway-bypass paths — a peer sends its own ServiceAccessToken as
// `Authorization: Bearer` (or in-band, e.g. a keyless WebSocket) with NO gateway header
// injection — the receiver must verify the token itself. aib-auth deliberately ships this
// as backend LOCAL verification (SDK verifyServiceToken / requireServiceToken), NOT an
// introspection endpoint, so verification is stateless and round-trip-free. This mirrors
// the server's utils.VerifyServiceToken + S2sAuthMiddleware contract.

const (
	// jwksPath is aib-auth's JWKS endpoint, relative to baseURL (§5①).
	jwksPath = "/auth/.well-known/jwks.json"

	// §5④⑤ expected claim values = aib-auth's JWT_ISSUER / JWT_INTERNAL_AUDIENCE.
	// ⚠️ DEPLOYMENT INVARIANT: these MUST equal the connected aib-auth's configured values
	// (these are its env *defaults*). If aib-auth runs with non-default iss/aud, EVERY
	// service token silently fails verification here — pin both sides together at deploy.
	serviceTokenIssuer   = "urn:aiblab:auth"     // iss
	serviceTokenAudience = "urn:aiblab:internal" // aud must contain this (user-aud tokens rejected)
	// TokenTypeServiceAccess is the typ claim of an aib-auth client_credentials token.
	TokenTypeServiceAccess = "ServiceAccessToken"
	serviceRole            = "SERVICE" // role claim

	// serviceTokenLeeway is the §5④ recommended clock-skew tolerance for exp.
	serviceTokenLeeway = 30 * time.Second
)

// ServiceTokenClaims are the verified identity claims of an aib-auth service token —
// identity only, no scopes (client_credentials tokens carry no scopes claim; a valid
// ServiceAccessToken IS the coarse internal-access grant, §5⑥).
type ServiceTokenClaims struct {
	Subject  string // sub — client UUID
	ClientID string // client_id — calling service identity (e.g. "wallpad-s2s")
	Typ      string // "ServiceAccessToken"
	Role     string // "SERVICE"
	Audience string // internal trust domain
}

// serviceTokenKeyfunc lazily builds the JWKS-backed keyfunc once (§5①: kid cache,
// concurrent-fetch dedup, periodic + unknown-kid refresh — all owned by keyfunc/jwkset).
// The refresh goroutine is bound to context.Background() so it lives for the process, not
// a single request.
func (c *AuthS2sClient) serviceTokenKeyfunc() (keyfunc.Keyfunc, error) {
	c.jwksOnce.Do(func() {
		c.jwksKeyfunc, c.jwksErr = keyfunc.NewDefaultCtx(context.Background(), []string{c.baseURL + jwksPath})
	})
	return c.jwksKeyfunc, c.jwksErr
}

// VerifyServiceToken locally verifies an inbound aib-auth service (client_credentials)
// token per s2s_manual_integration_guide §5 and returns its identity claims. It is
// FAIL-CLOSED: any error (bad signature, wrong iss/aud, expired, wrong typ/role, JWKS
// unavailable, unknown kid) means the caller MUST reject the request (401).
//
// The algorithm is pinned to RS256 by the parser (WithValidMethods), so alg-confusion
// ("none", or HMAC keyed by the RSA public key) is rejected before key lookup. The
// vetted golang-jwt + keyfunc libraries handle signature, JWKS fetch/cache/rotation, and
// concurrency — §5 explicitly forbids hand-rolling these.
func (c *AuthS2sClient) VerifyServiceToken(_ context.Context, tokenStr string) (*ServiceTokenClaims, error) {
	kf, err := c.serviceTokenKeyfunc()
	if err != nil {
		return nil, fmt.Errorf("JWKS verifier unavailable: %w", err)
	}

	var claims jwt.MapClaims
	token, err := jwt.ParseWithClaims(tokenStr, &claims, kf.Keyfunc,
		jwt.WithValidMethods([]string{"RS256"}), // §5② alg pin (none / HS* rejected)
		jwt.WithIssuer(serviceTokenIssuer),      // §5④ iss
		jwt.WithAudience(serviceTokenAudience),  // §5④ aud ⊇ internal (user-aud rejected)
		jwt.WithExpirationRequired(),            // §5④ exp required
		jwt.WithLeeway(serviceTokenLeeway),      // §5④ ~30s skew
	)
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("service token invalid: %w", err)
	}

	// §5⑤ purpose claims — custom, not validated by the standard parser options.
	typ, _ := claims["typ"].(string)
	role, _ := claims["role"].(string)
	if typ != TokenTypeServiceAccess {
		return nil, fmt.Errorf("not a service token (typ=%q)", typ)
	}
	if role != serviceRole {
		return nil, fmt.Errorf("token role is not SERVICE (role=%q)", role)
	}

	// §5⑥ identify the calling service.
	sub, _ := claims["sub"].(string)
	clientID, _ := claims["client_id"].(string)
	return &ServiceTokenClaims{
		Subject:  sub,
		ClientID: clientID,
		Typ:      typ,
		Role:     role,
		Audience: serviceTokenAudience,
	}, nil
}
