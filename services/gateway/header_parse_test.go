package main

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// tykGroups encodes a JWT *array* claim (groups, roles) exactly as live Tyk injects it
// into X-User-Groups — comma-joined, URL-encoded. aib-auth keeps groups/roles as arrays
// (RFC 9068 §7.2.1 / SCIM), so this remains the wire shape for X-User-Groups. Handler
// tests MUST build group headers with tykGroups (not a JSON literal) so they exercise the
// real parseTykHeaderList path. See TestParseTykHeaderList.
func tykGroups(vals ...string) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = url.QueryEscape(v)
	}
	return strings.Join(parts, ",")
}

// tykScopes encodes the JWT `scope` claim exactly as live Tyk injects it into
// X-User-Scopes under aib-auth v0.15.0 — a SPACE-separated, VERBATIM string (RFC 8693
// §4.2 / RFC 9068 §2.2.3.2). aib-auth renamed the array `scopes` claim to a singular
// space-delimited `scope` string, which Tyk passes through with NO URL-encoding. Handler
// tests MUST build scope headers with tykScopes (not tykGroups, not a JSON literal) so
// they exercise the real parseScopeHeader path. See TestParseScopeHeader.
func tykScopes(vals ...string) string {
	return strings.Join(vals, " ")
}

// X-User-Groups carries a JWT array claim (groups), which Tyk renders comma-joined and
// URL-encoded — NOT a JSON array. Captured live from tykio/tyk-gateway:v5.8.14 via
// `$tyk_context.jwt_claims_groups`:
//
//	groups ["omnihub-residents"]            -> X-User-Groups: omnihub-residents
//	groups ["a:b","c:d"]                    -> X-User-Groups: a%3Ab,c%3Ad
//
// The parser splits on comma first, then URL-decodes each token (decode-first would
// mis-split on an encoded %2C). This is the wire contract for array claims (auth.md §2.5).
func TestParseTykHeaderList(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "single group renders without brackets or commas",
			in:   "omnihub-residents",
			want: []string{"omnihub-residents"},
		},
		{
			name: "multi-value array (colon encoded)",
			in:   "a%3Ab,c%3Ad",
			want: []string{"a:b", "c:d"},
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

// X-User-Scopes carries the JWT `scope` claim (aib-auth v0.15.0) — a SPACE-separated,
// VERBATIM string, NOT an array and NOT URL-encoded. Captured shape via
// `$tyk_context.jwt_claims_scope`:
//
//	scope "admin:* omnihub:resident"        -> X-User-Scopes: admin:* omnihub:resident
//	scope "omnihub:resident"                -> X-User-Scopes: omnihub:resident
//
// The parser splits on whitespace (strings.Fields) and does NOT URL-decode — the value
// passes through Tyk verbatim, so decoding would corrupt any literal % a scope contained.
// (System scope-tokens contain no spaces, per RFC 6749 §3.3 scope-token grammar.)
func TestParseScopeHeader(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "space-separated multi-scope (colon and star verbatim, no encoding)",
			in:   "admin:* omnihub:resident",
			want: []string{"admin:*", "omnihub:resident"},
		},
		{
			name: "single scope",
			in:   "omnihub:resident",
			want: []string{"omnihub:resident"},
		},
		{
			name: "critical scope",
			in:   "omnihub:resident omnihub:critical",
			want: []string{"omnihub:resident", "omnihub:critical"},
		},
		{
			name: "collapses runs of whitespace and trims edges",
			in:   "  admin:*   omnihub:resident  ",
			want: []string{"admin:*", "omnihub:resident"},
		},
		{
			name: "verbatim — a literal percent escape is NOT decoded",
			in:   "data%3Aread",
			want: []string{"data%3Aread"},
		},
		{
			name: "empty header yields nil",
			in:   "",
			want: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseScopeHeader(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("parseScopeHeader(%q) = %#v, want %#v", c.in, got, c.want)
			}
		})
	}
}
