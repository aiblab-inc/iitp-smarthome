package main

import (
	"net/http/httptest"
	"testing"
)

// TestParseMockAuthScopes covers default / override / trim / blank handling (#10).
func TestParseMockAuthScopes(t *testing.T) {
	d := parseMockAuthScopes("")
	if !containsString(d, "admin:*") || !containsString(d, "omnihub:resident") || !containsString(d, "omnihub:critical") {
		t.Errorf("unset must default to resident+critical+admin:*, got %v", d)
	}
	if n := parseMockAuthScopes("omnihub:resident"); len(n) != 1 || n[0] != "omnihub:resident" {
		t.Errorf("narrow override wrong: %v", n)
	}
	if m := parseMockAuthScopes(" omnihub:resident , , admin:* "); len(m) != 2 || m[0] != "omnihub:resident" || m[1] != "admin:*" {
		t.Errorf("trim/empty-token handling wrong: %v", m)
	}
	if b := parseMockAuthScopes("   "); !containsString(b, "admin:*") {
		t.Errorf("blank must fall back to default, got %v", b)
	}
}

// TestMockAuth_DefaultIncludesAdmin verifies a MOCK_AUTH session carries admin:* by default
// so admin:*-gated routes (member-profiles list, M6/M7) are reachable under mock (#10).
func TestMockAuth_DefaultIncludesAdmin(t *testing.T) {
	prev := GlobalConfig
	defer func() { GlobalConfig = prev }()
	GlobalConfig = &Config{MockAuth: true, MockAuthScopes: parseMockAuthScopes("")}

	sess, err := (&GatewayServer{}).authenticate(httptest.NewRequest("GET", "/api/member-profiles", nil))
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if !containsString(sess.Scopes, "admin:*") {
		t.Errorf("mock session must include admin:* by default, got %v", sess.Scopes)
	}
}

// TestMockAuth_FallbackWhenUnset verifies a manually-built Config without MockAuthScopes
// (as in unit tests like extTestServer) still yields the default via mockAuthScopes() fallback.
func TestMockAuth_FallbackWhenUnset(t *testing.T) {
	prev := GlobalConfig
	defer func() { GlobalConfig = prev }()
	GlobalConfig = &Config{MockAuth: true} // MockAuthScopes nil

	sess, _ := (&GatewayServer{}).authenticate(httptest.NewRequest("GET", "/", nil))
	if !containsString(sess.Scopes, "omnihub:resident") || !containsString(sess.Scopes, "admin:*") {
		t.Errorf("nil MockAuthScopes must fall back to default, got %v", sess.Scopes)
	}
}

// TestMockAuth_Narrowing verifies MOCK_AUTH_SCOPES can narrow the mock session (e.g. to
// exercise the non-admin 403 path deterministically).
func TestMockAuth_Narrowing(t *testing.T) {
	prev := GlobalConfig
	defer func() { GlobalConfig = prev }()
	GlobalConfig = &Config{MockAuth: true, MockAuthScopes: parseMockAuthScopes("omnihub:resident")}

	sess, _ := (&GatewayServer{}).authenticate(httptest.NewRequest("GET", "/", nil))
	if containsString(sess.Scopes, "admin:*") || containsString(sess.Scopes, "omnihub:critical") {
		t.Errorf("narrowed mock must not carry admin:*/critical, got %v", sess.Scopes)
	}
	if !containsString(sess.Scopes, "omnihub:resident") {
		t.Errorf("narrowed mock must still carry resident, got %v", sess.Scopes)
	}
}
