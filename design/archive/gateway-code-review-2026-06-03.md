# Gateway 코드 리뷰 — 2026-06-03

## 수정 완료 항목 (4개)

| # | 내용 | 커밋 |
|---|------|------|
| ✅ F1 | MOCK_AUTH fail-open → fail-closed (명시적 `"true"` 아니면 기본 false) | `eabb80a` |
| ✅ F2 | WS 업그레이드 시 익명 폴백 허용 → 401 반환 | `eabb80a` |
| ✅ F3 | 모든 Tx 함수에서 Redis mirror를 tx.Commit() 전에 수행 → Commit 후 best-effort | `eabb80a` |
| ✅ F4 | responseCache 쓰기 후 캐시 미무효화 → `invalidate()` 추가 및 5개 write 핸들러에서 호출 | `eabb80a` |
| — | Finding #2 (authenticate()가 클라이언트 헤더 신뢰) → **Dismiss** (Tyk API Gateway 신뢰 전제 확인됨) | — |

---

## 미처리 항목 (7개)

### HIGH

**H1 — WS control 경로 인가(authorization) 검사 부재**
- 파일: `services/gateway/main.go:1143-1171`
- 문제: `handleWebSocket`은 인증만 수행하고 역할 기반 인가를 하지 않는다. `control` 메시지는 `s.matterClient.InvokeCommand()`를 즉시 호출하므로, 인증된 `member` 사용자도 임의의 Matter 명령(도어락 포함)을 실행할 수 있다. REST 경로에서는 동일 행위가 `SYSTEM_ADMIN`으로 게이트됨(`main.go:738`, `776`).
- 시드 데이터에 `node-0005` = "세대 현관도어락"이 존재하므로 위험 표면이 구체적임.
- 권장 수정: control 분기에 최소 역할 검사 추가. 정책 예시:
  - 일반 기기 제어: `member` 허용
  - 도어락 등 민감 클러스터: `SYSTEM_ADMIN` 요구
- **결정 필요**: member가 WS로 제어 가능한 기기 범위를 스펙에서 확정해야 최종 구현 가능.

---

### MEDIUM

**M1 — `authorize()`에서 "owner" 역할 도달 불가 — 기기 DELETE 로직 모순**
- 파일: `services/gateway/main.go:776` (호출), `main.go:519-540` (정의)
- 문제: 기기 DELETE는 `s.authorize(w, r, "owner")`를 요구하지만, `authorize()`는 `SYSTEM_ADMIN` 또는 `member` 두 역할만 처리한다. `"owner"`는 코드 어디에도 정의/발급되지 않아 사실상 이 경로는 SYSTEM_ADMIN 전용이 된다.
- fail-closed이므로 권한 상승 취약점은 아니나, dead branch / 스펙 불일치.
- **결정 필요**: member가 자기 기기를 삭제할 수 있어야 하는지 여부.
  - 그렇다면: `"member"` 역할로 수정
  - 아니라면: `"SYSTEM_ADMIN"`으로 명시하고 "owner" 제거

**M2 — `DeleteSpaceTx` 쿼리 에러 시 고아 참조 발생**
- 파일: `services/gateway/db.go:292-306`
- 문제: 영향받는 기기를 수집하는 `tx.QueryContext`가 에러를 반환하면 `if err == nil { ... }` 블록이 건너뛰어져 `UPDATE device_registrations SET space_id = ''`가 실행되지 않는다. 그런데도 space DELETE는 그대로 커밋되어, 삭제된 space를 가리키는 `space_id`를 가진 기기 행이 고아로 남는다.
- 권장 수정:
  ```go
  rows, err := tx.QueryContext(...)
  if err != nil {
      tx.Rollback()
      return fmt.Errorf("failed to query devices for space %s: %w", id, err)
  }
  ```
  쿼리 에러를 무시하지 않고 롤백 후 반환한다.

**M3 — WS CheckOrigin 전체 허용 (CSWSH 표면)**
- 파일: `services/gateway/main.go:40-42`
- 문제: `CheckOrigin`이 무조건 `true`를 반환한다. 현재는 쿼리 파라미터 토큰 방식이라 위험이 제한적이나, 프로덕션에서는 허용 오리진을 제한해야 한다.
- 권장 수정: `MOCK_AUTH`(개발환경) 플래그에 따라 분기하여 프로덕션에서는 오리진 화이트리스트를 적용한다.

---

### LOW

**L1 — `verifyUserToken` trace ID 릴레이 항상 실패 (dead code)**
- 파일: `services/gateway/main.go:479-486`
- 문제: `ctx.Value("x-request-id")`로 bare string 키를 읽지만, `r.Context()`에 이 키를 `context.WithValue`로 채우는 코드가 없다. 이 분기는 항상 false가 되어 auth 서버 백채널 호출에 trace ID가 절대 전파되지 않는다.
- 권장 수정: 호출부에서 `r.Header.Get("X-Request-Id")` 값을 인자로 넘기거나, 미들웨어에서 `context.WithValue`로 주입한다.

**L2 — S2S 크레덴셜 미설정 시 테스트 기본값으로 조용히 부팅**
- 파일: `services/gateway/main.go:256-263`
- 문제: `S2S_CLIENT_ID`/`S2S_CLIENT_SECRET` 미설정 시 `"test-client-cc"`/`"test-secret-cc"`로 채워진다. 프로덕션 배포 시 환경변수 누락이 조용히 통과될 수 있다.
- 권장 수정: 비-MockAuth 모드에서 해당 환경변수가 비어 있으면 부팅 중단(fail-fast) 또는 ERROR 로그.

**L3 — `structpb.NewStruct` 에러 무시**
- 파일: `services/gateway/main.go:1145`
- 문제: `params, _ := structpb.NewStruct(req.Value)` — 에러를 버려 지원하지 않는 타입 입력 시 nil params가 Matter로 전달된다.
- 권장 수정:
  ```go
  params, err := structpb.NewStruct(req.Value)
  if err != nil {
      sendWSError(conn, mu, "invalid params: "+err.Error())
      return
  }
  ```

---

## 우선순위 권고

1. **H1** — WS 인가 정책 결정 후 구현 (스펙 확정 필요)
2. **M1** — "owner" 역할 정책 결정 후 정리 (스펙 확정 필요)
3. **M2** — `DeleteSpaceTx` 고아 참조 수정 (코드 버그, 즉시 수정 가능)
4. **L3** — `structpb.NewStruct` 에러 처리 (단순 수정)
5. **L2** — S2S 크레덴셜 fail-fast (배포 전 적용)
6. **M3**, **L1** — 프로덕션 배포 준비 단계에서 처리
