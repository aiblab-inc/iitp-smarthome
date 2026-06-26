package main

import (
	"testing"
	"time"
)

// pullTimeoutFromEnv 는 무응답 레지스트리가 reconcile 루프를 무한 블록하지 못하게 하는 pull 데드라인을 정한다.
// 미설정·malformed·비양수는 기본값(5분)으로 떨어지고, 유효 duration 만 오버라이드해야 한다.
func TestPullTimeoutFromEnv(t *testing.T) {
	cases := []struct {
		name string
		set  bool
		val  string
		want time.Duration
	}{
		{"unset", false, "", defaultPullTimeout},
		{"valid override", true, "30s", 30 * time.Second},
		{"valid minutes", true, "2m", 2 * time.Minute},
		{"empty", true, "", defaultPullTimeout},
		{"malformed", true, "abc", defaultPullTimeout},
		{"zero", true, "0s", defaultPullTimeout},
		{"negative", true, "-5s", defaultPullTimeout},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.set {
				t.Setenv(envPullTimeout, c.val)
			} else {
				t.Setenv(envPullTimeout, "")
			}
			if got := pullTimeoutFromEnv(); got != c.want {
				t.Fatalf("pullTimeoutFromEnv() = %v, want %v", got, c.want)
			}
		})
	}
}

// parseConfigVersion 은 reconcile 무결성 백스톱(라벨 ≠ supervisor.db → stale 재생성, §8.4)의 근거다.
// 부재·malformed 라벨은 -1(stale)로 떨어져 항상 재생성을 유발해야 한다.
func TestParseConfigVersion(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		want   int64
	}{
		{"valid", map[string]string{labelConfigVersion: "7"}, 7},
		{"zero", map[string]string{labelConfigVersion: "0"}, 0},
		{"absent", map[string]string{labelManaged: "true"}, -1},
		{"nil map", nil, -1},
		{"malformed", map[string]string{labelConfigVersion: "abc"}, -1},
		{"empty", map[string]string{labelConfigVersion: ""}, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseConfigVersion(c.labels); got != c.want {
				t.Fatalf("parseConfigVersion(%v) = %d, want %d", c.labels, got, c.want)
			}
		})
	}
}
