# design/archive — 보관 문서 (명시)

구현이 완료되었거나 더 이상 활성 설계의 정본이 아닌 문서를 보관한다.

> **읽기 규칙:** 이 폴더의 문서는 **명시적으로 지정받기 전에는 읽지 않는다.** 살아있는 설계 정본(SSOT)이 아니므로 평시 컨텍스트에 포함하지 않는다. 특정 문서가 필요하면 사용자가 파일명을 지정한다.

## 보관 목록 (이관 2026-06-23)

| 문서 | 사유 | 정본/후속 |
|---|---|---|
| `architecture_option_1_single_llm.md` | 초기 아키텍처 비교 — **미채택 옵션**, 결정 완료(2026-05-29) | 현 아키텍처 = `DESIGN.md` (Redis+gRPC 하이브리드) |
| `architecture_option_2_hybrid_multi_llm.md` | 초기 아키텍처 비교 논의(VRAM 최적화) — 정본은 `DESIGN.md`에 정착 | `DESIGN.md` |
| `gateway-code-review-2026-06-03.md` | 일자 코드 리뷰 — "수정 완료" 처리됨 | (없음, 일회성) |
| `message-flows.md` | 스스로 "파생 문서"라 명시한 도식 요약본, inbound 참조 0 | 정본 = `ipc-contracts.md`(gRPC) · `redis-keys.md`(채널) |
| `implementation-plan.md` | D17 단계별 구현 로드맵 — **DESIGN.md에서 전부 ✅ 완료**, 역할 종료 | `DESIGN.md` D17 섹션 |
| `handoff-aib-auth-B3-profile-write.md` | aib-auth 향 B3 요청서 — **DESIGN.md §1387에서 ✅ 완료(2026-06-21)** 로 기록, 목적 충족 (저장소 내 유일한 aib-auth 요청 문서) | `DESIGN.md` §1387 · `auth.md §2.9 B3` |
| `automation-predictive.md` | 능동형 자동화 제안 — **post-MVP 미구현**, 활성 트랙 아님 | 메신저 통지 규칙은 여전히 본 문서 §5 인용(`integration-messengers.md`) |

## 보관하지 않은 경계 문서 (활성 유지)

- `features.md` · `risks.md` · `test-prerequisites.md` — 미구현 항목 포함 살아있는 기획/준비 문서
