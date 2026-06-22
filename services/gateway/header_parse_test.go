package main

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// tykList encodes identity-list values (scopes, groups) exactly as live Tyk injects
// them into X-User-Scopes / X-User-Groups — comma-joined, URL-encoded. Handler tests
// MUST build these headers with tykList (not a JSON literal) so they exercise the same
// parseTykHeaderList path as production; a JSON literal is a fiction Tyk never emits and
// is what let the comma/URL-encode bug survive the first time. See TestParseTykHeaderList.
func tykList(vals ...string) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = url.QueryEscape(v)
	}
	return strings.Join(parts, ",")
}

// Tyk renders a JWT array claim (e.g. `scopes`) into an injected header as a
// comma-joined, URL-encoded string — NOT a JSON array. Captured live from
// tykio/tyk-gateway:v5.8.14 via `$tyk_context.jwt_claims_scopes`:
//
//	scopes ["admin:*","omnihub:resident"]  ->  X-User-Scopes: admin%3A%2A,omnihub%3Aresident
//	groups ["omnihub-residents"]           ->  X-User-Groups: omnihub-residents
//
// The parser must split on comma first, then URL-decode each token (decode-first
// would mis-split on an encoded %2C). This is the real auth wire contract.
func TestParseTykHeaderList(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "real captured multi-scope value (colon and star encoded)",
			in:   "admin%3A%2A,omnihub%3Aresident",
			want: []string{"admin:*", "omnihub:resident"},
		},
		{
			name: "single value renders without brackets or commas",
			in:   "omnihub-residents",
			want: []string{"omnihub-residents"},
		},
		{
			name: "critical scope",
			in:   "omnihub%3Aresident,omnihub%3Acritical",
			want: []string{"omnihub:resident", "omnihub:critical"},
		},
		{
			// Forward-compat: aib-auth's pending fix emits JWT claims as a plain
			// comma-string (not a JSON array), which Tyk passes through WITHOUT
			// URL-encoding. The parser must still produce the same result — the
			// URL-decode step is a no-op on tokens that contain no % escapes.
			name: "aib-auth comma-string claim (unencoded) — forward-compat",
			in:   "admin:*,omnihub:resident",
			want: []string{"admin:*", "omnihub:resident"},
		},
		{
			name: "empty header yields nil",
			in:   "",
			want: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseTykHeaderList(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("parseTykHeaderList(%q) = %#v, want %#v", c.in, got, c.want)
			}
		})
	}
}
