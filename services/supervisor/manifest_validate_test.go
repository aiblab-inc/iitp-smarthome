package main

import "testing"

// validateExtManifest 는 AddCatalogEntry 입력의 임베드 manifest 내부 형식(§8.5)을 검증한다.
// proto 가 entry 를 opaque Struct(pass-through)로 두므로 와이어에선 무검증 — 이 게이트가 없으면
// 형식 오류가 그대로 sys:services→Agent 로 샌다(라이브 E2E 2026-06-23 kma flat-string events).
func TestValidateExtManifest(t *testing.T) {
	// 정상: name/version 미선언(entry 정본), events=객체{type},
	// context_contributions=section_title+format_template+slot+events(타입 참조).
	valid := map[string]any{
		"tools": []any{},
		"events": []any{
			map[string]any{"type": "current_updated"},
			map[string]any{"type": "forecast_updated"},
		},
		"context_contributions": []any{
			map[string]any{
				"section_title":   "현재 야외 기상 실황",
				"format_template": "기온 {temp}",
				"slot":            "current",
				"events":          []any{"current_updated"},
			},
		},
	}
	if err := validateExtManifest(valid); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}

	// events 가 flat 문자열이면 거부 — 채널 하드코딩 금지(도출형 강제, 계약 §107-108)
	if err := validateExtManifest(map[string]any{
		"events": []any{"omnihub:event:ext:kma:current_updated"},
	}); err == nil {
		t.Fatal("flat-string events must be rejected")
	}

	// events[].type 누락 거부
	if err := validateExtManifest(map[string]any{
		"events": []any{map[string]any{"payload_schema": map[string]any{}}},
	}); err == nil {
		t.Fatal("events[].type missing must be rejected")
	}

	// 확장 context_contributions 는 slot 필수(redis_cache_key 아님 — supervisor 도출)
	if err := validateExtManifest(map[string]any{
		"context_contributions": []any{map[string]any{"section_title": "x", "format_template": "y"}},
	}); err == nil {
		t.Fatal("context_contributions[].slot missing must be rejected")
	}

	// section_title / format_template 누락 거부
	if err := validateExtManifest(map[string]any{
		"context_contributions": []any{map[string]any{"format_template": "y", "slot": "current"}},
	}); err == nil {
		t.Fatal("section_title missing must be rejected")
	}

	// events·context_contributions 없으면(빈 확장) 통과
	if err := validateExtManifest(map[string]any{"tools": []any{}}); err != nil {
		t.Fatalf("manifest without events/contribs should pass: %v", err)
	}
}

// manifest.ui(D32 확장 전용 웹 UI 선언) — 느슨 검증: 구조·slot 존재만 강제, widget 타입 값은
// 자유(unknown 타입 = 렌더러 text 폴백). 바인딩은 context_contributions 선언 slot 참조만.
func TestValidateExtManifestUI(t *testing.T) {
	base := func(ui map[string]any) map[string]any {
		return map[string]any{
			"context_contributions": []any{map[string]any{
				"section_title": "실황", "format_template": "기온 {temp}", "slot": "current",
			}},
			"ui": ui,
		}
	}
	// 정상: title + page(선언 slot 참조), unknown widget 타입도 통과(렌더러 폴백 전제)
	if err := validateExtManifest(base(map[string]any{
		"title":       map[string]any{"ko": "날씨"},
		"icon":        "weather",
		"home_widget": map[string]any{"widget": "stat", "slot": "current"},
		"page": []any{
			map[string]any{"widget": "stat", "slot": "current"},
			map[string]any{"widget": "hologram_v9", "slot": "current"}, // unknown 타입 허용
		},
	})); err != nil {
		t.Fatalf("valid ui rejected: %v", err)
	}
	// title 누락/공백 거부
	if err := validateExtManifest(base(map[string]any{
		"page": []any{map[string]any{"widget": "stat", "slot": "current"}},
	})); err == nil {
		t.Fatal("ui.title missing must be rejected")
	}
	// page 비배열·빈 배열 거부
	if err := validateExtManifest(base(map[string]any{
		"title": map[string]any{"ko": "날씨"}, "page": []any{},
	})); err == nil {
		t.Fatal("ui.page empty must be rejected")
	}
	// 미선언 slot 바인딩 거부(자유 데이터소스 차단)
	if err := validateExtManifest(base(map[string]any{
		"title": map[string]any{"ko": "날씨"},
		"page":  []any{map[string]any{"widget": "stat", "slot": "ghost"}},
	})); err == nil {
		t.Fatal("ui widget binding to undeclared slot must be rejected")
	}
	// widget 타입 누락 거부
	if err := validateExtManifest(base(map[string]any{
		"title": map[string]any{"ko": "날씨"},
		"page":  []any{map[string]any{"slot": "current"}},
	})); err == nil {
		t.Fatal("ui widget without widget type must be rejected")
	}
	// home_widget 도 동일 검증(미선언 slot 거부)
	if err := validateExtManifest(base(map[string]any{
		"title":       map[string]any{"ko": "날씨"},
		"home_widget": map[string]any{"widget": "stat", "slot": "ghost"},
		"page":        []any{map[string]any{"widget": "stat", "slot": "current"}},
	})); err == nil {
		t.Fatal("home_widget binding to undeclared slot must be rejected")
	}
	// ui 자체가 없으면(전용 화면 없는 확장) 통과
	if err := validateExtManifest(map[string]any{"tools": []any{}}); err != nil {
		t.Fatalf("manifest without ui should pass: %v", err)
	}
}

// manifest.name / manifest.version 는 entry.name/version 의 중복 — 선언 금지(name 은 Supervisor 가
// entry.name 에서 주입·덮어씀, version 은 미사용). 게이트가 입력에서 거부해 중복·footgun 차단.
func TestValidateExtManifestRejectsNameVersion(t *testing.T) {
	if err := validateExtManifest(map[string]any{"name": "kma"}); err == nil {
		t.Fatal("manifest.name must be rejected (entry.name 정본, Supervisor 주입)")
	}
	if err := validateExtManifest(map[string]any{"version": "1.0.0"}); err == nil {
		t.Fatal("manifest.version must be rejected (entry.version 정본)")
	}
}

// context_contributions[].events 는 타입 참조([a-z0-9_])만 — full 채널 문자열(콜론 포함) 금지.
// 채널은 omnihub:event:ext:{name}:{type}로 Agent 가 도출 매칭한다(라우팅 §117).
func TestValidateExtManifestContribEventsType(t *testing.T) {
	// full 채널 문자열 → 거부
	if err := validateExtManifest(map[string]any{
		"context_contributions": []any{map[string]any{
			"section_title": "x", "format_template": "y", "slot": "current",
			"events": []any{"omnihub:event:ext:kma:current_updated"},
		}},
	}); err == nil {
		t.Fatal("context_contributions[].events full-channel string must be rejected")
	}
	// 타입 참조 → 통과
	if err := validateExtManifest(map[string]any{
		"context_contributions": []any{map[string]any{
			"section_title": "x", "format_template": "y", "slot": "current",
			"events": []any{"current_updated"},
		}},
	}); err != nil {
		t.Fatalf("context_contributions[].events type ref should pass: %v", err)
	}
}
