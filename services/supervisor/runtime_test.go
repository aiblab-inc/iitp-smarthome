package main

import "testing"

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
