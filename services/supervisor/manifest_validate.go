package main

import (
	"fmt"
	"regexp"
	"strings"
)

// extSlotTypeRe — slot·event type 식별자(채널/상태키 suffix). relay slotTypeRe(server.go §22)와 동일 charset.
var extSlotTypeRe = regexp.MustCompile(`^[a-z0-9_]+$`)

// validateExtManifest 는 확장 manifest 내부 형식을 §8.5 정본 스키마로 검증한다(AddCatalogEntry 게이트).
// proto entry 는 opaque Struct(pass-through)라 와이어에선 무검증 — 이 게이트가 없으면 형식 오류가
// sys:services→Agent 로 그대로 샌다(라이브 E2E 2026-06-23 kma flat-string events). 확장 규칙:
//   - events[]: 객체 배열, 각 type 필수([a-z0-9_]). 채널은 omnihub:event:ext:{name}:{type}로 도출되므로
//     full 채널 문자열 하드코딩 금지(계약 §107-108).
//   - context_contributions[]: section_title·format_template·slot 필수. redis_cache_key 는 확장이 선언하지
//     않고 Supervisor 가 slot 에서 도출한다(계약 §114-115).
func validateExtManifest(manifest map[string]any) error {
	// name/version 은 entry.name/version 의 중복이라 선언 금지 — name 은 Supervisor 가 entry.name 에서
	// 주입·덮어쓰고(redispub.go), version 은 어디서도 안 읽힌다. footgun(시드 불일치) 차단(§8.5 정합).
	if _, has := manifest["name"]; has {
		return structErr("manifest.name must not be declared — entry.name 이 정본(Supervisor 가 주입)")
	}
	if _, has := manifest["version"]; has {
		return structErr("manifest.version must not be declared — entry.version 이 정본")
	}
	if ev, present := manifest["events"]; present {
		list, ok := ev.([]any)
		if !ok {
			return structErr("manifest.events must be an array")
		}
		for i, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				return structErr("manifest.events[%d] must be an object {type,...} — full 채널 문자열 금지(채널은 omnihub:event:ext:{name}:{type}로 도출)", i)
			}
			t, _ := obj["type"].(string)
			if !extSlotTypeRe.MatchString(t) {
				return structErr("manifest.events[%d].type %q invalid (required, [a-z0-9_])", i, t)
			}
		}
	}
	declaredSlots := map[string]bool{}
	if cc, present := manifest["context_contributions"]; present {
		list, ok := cc.([]any)
		if !ok {
			return structErr("manifest.context_contributions must be an array")
		}
		for i, item := range list {
			obj, ok := item.(map[string]any)
			if !ok {
				return structErr("manifest.context_contributions[%d] must be an object", i)
			}
			if s, _ := obj["section_title"].(string); strings.TrimSpace(s) == "" {
				return structErr("manifest.context_contributions[%d].section_title is required", i)
			}
			if f, _ := obj["format_template"].(string); f == "" {
				return structErr("manifest.context_contributions[%d].format_template is required", i)
			}
			slot, _ := obj["slot"].(string)
			if !extSlotTypeRe.MatchString(slot) {
				return structErr("manifest.context_contributions[%d].slot %q invalid (확장은 slot 필수·[a-z0-9_]; redis_cache_key 는 Supervisor 도출)", i, slot)
			}
			declaredSlots[slot] = true
			// events 는 타입 참조([a-z0-9_])만 — full 채널 문자열 금지. 채널은 omnihub:event:ext:{name}:{type}로
			// Agent 가 도출 매칭(§117). name 하드코딩 제거(top-level events 와 동일 원칙).
			if evs, ok := obj["events"]; ok {
				evlist, ok := evs.([]any)
				if !ok {
					return structErr("manifest.context_contributions[%d].events must be an array", i)
				}
				for j, e := range evlist {
					es, ok := e.(string)
					if !ok || !extSlotTypeRe.MatchString(es) {
						return structErr("manifest.context_contributions[%d].events[%d] %v must be an event type ([a-z0-9_]) — full 채널 문자열 금지", i, j, e)
					}
				}
			}
		}
	}
	if ui, present := manifest["ui"]; present {
		if err := validateExtUI(ui, declaredSlots); err != nil {
			return err
		}
	}
	return nil
}

// validateExtUI 는 확장 전용 웹 UI 선언(D32, extension-contract §3.1 ui)을 검증한다.
// 느슨 검증(설계 확정 2026-07-16): 구조·slot 존재만 강제하고 widget 타입 값은 열어 둔다 —
// unknown 타입은 @omnihub/ui 렌더러가 text 폴백으로 graceful degrade(렌더러가 카탈로그보다
// 뒤처져도 안 깨짐). 바인딩은 context_contributions[].slot 참조만(자유 데이터소스 없음).
func validateExtUI(ui any, declaredSlots map[string]bool) error {
	obj, ok := ui.(map[string]any)
	if !ok {
		return structErr("manifest.ui must be an object")
	}
	title, ok := obj["title"].(map[string]any)
	if !ok {
		return structErr("manifest.ui.title is required ({en,ko})")
	}
	en, _ := title["en"].(string)
	ko, _ := title["ko"].(string)
	if strings.TrimSpace(en) == "" && strings.TrimSpace(ko) == "" {
		return structErr("manifest.ui.title must have a non-empty en or ko")
	}
	if hw, present := obj["home_widget"]; present {
		if err := validateExtUIWidget(hw, declaredSlots, "manifest.ui.home_widget"); err != nil {
			return err
		}
	}
	page, ok := obj["page"].([]any)
	if !ok || len(page) == 0 {
		return structErr("manifest.ui.page must be a non-empty array of widgets")
	}
	for i, w := range page {
		if err := validateExtUIWidget(w, declaredSlots, fmt.Sprintf("manifest.ui.page[%d]", i)); err != nil {
			return err
		}
	}
	return nil
}

func validateExtUIWidget(w any, declaredSlots map[string]bool, path string) error {
	obj, ok := w.(map[string]any)
	if !ok {
		return structErr("%s must be an object {widget,slot,...}", path)
	}
	if typ, _ := obj["widget"].(string); strings.TrimSpace(typ) == "" {
		return structErr("%s.widget is required (타입 값은 자유 — 렌더러 미지원 타입은 text 폴백)", path)
	}
	slot, _ := obj["slot"].(string)
	if !extSlotTypeRe.MatchString(slot) {
		return structErr("%s.slot %q invalid (required, [a-z0-9_])", path, slot)
	}
	if !declaredSlots[slot] {
		return structErr("%s.slot %q not declared in context_contributions (UI 바인딩은 선언된 slot 참조만)", path, slot)
	}
	return nil
}
