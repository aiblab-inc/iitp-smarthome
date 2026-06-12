# 예측 자동화 설계 (Predictive Automation)

> 최종 업데이트: 2026-05-26  
> 관련 문서: [svc-agent.md](svc-agent.md), [svc-scheduler.md](svc-scheduler.md), [db-schema.md](db-schema.md)  
> 출처: features.md §1.1

---

## 1. 역할

사용자가 수동으로 반복 수행한 기기 조작 패턴을 DuckDB 시계열 로그에서 자동 감지하여 자동화 규칙 후보를 생성하고 승인을 요청한다.

---

## 2. 데이터 파이프라인

```
matter:attribute_changed 이벤트
  → Agent DuckDB device_state_log 적재
        (ts, node_id, endpoint_id, cluster_id, attribute, value, source="user")

매주 일요일 23:00 KST (Scheduler cron)
  → Agent: PredictiveAnalysis 태스크 실행
        → DuckDB 패턴 쿼리
        → 패턴 → automation_rule 후보 생성
        → LLM 제안 문장 생성
        → 사용자에게 전달
```

**source 필드 구분:** `source="user"` (사용자 수동 조작) vs `source="rule"` (자동화 실행). 패턴 분석은 `source="user"` 데이터만 사용한다.

---

## 3. 패턴 감지 쿼리

```sql
-- 시간대별 빈도 높은 (node_id, endpoint_id, attribute, value) 조합 추출
-- 최근 2주(14일), 동일 시간대(hour 기준), 5회 이상 반복
SELECT
    node_id,
    endpoint_id,
    cluster_id,
    attribute,
    value,
    CAST(EXTRACT(hour FROM ts) AS INTEGER) AS hour,
    count(*) AS freq
FROM device_state_log
WHERE source = 'user'
  AND ts >= now() - 14 * INTERVAL '1 day'
GROUP BY node_id, endpoint_id, cluster_id, attribute, value,
         EXTRACT(hour FROM ts)
HAVING count(*) >= 5
ORDER BY freq DESC
LIMIT 10
```

---

## 4. 후보 규칙 생성

패턴 쿼리 결과를 `automation_rule` 후보(상태: `pending_approval`)로 변환한다.

```python
class PendingRule(TypedDict):
    id: str               # "pred-{uuid}"
    node_id: str
    endpoint_id: int
    cluster_id: int
    attribute: str
    value: str
    cron_expr: str        # time_slot → cron 표현식 (예: "0 23 * * *")
    freq: int
    suggestion_text: str  # LLM 생성 자연어 제안
```

**LLM 제안 생성 (automation_graph 재활용):**

```python
AutomationState = {
    "rule_id": "pred-analysis",
    "trigger": {"type": "predictive_analysis", "patterns": [...패턴 목록...]},
    "home": home_context.snapshot(),
    "tool_call_count": 0
}
# automation_graph.invoke(state) → suggestion_text 반환
```

---

## 5. 사용자 전달 및 승인

제안은 SQLite `pending_suggestions`에 저장되고 두 경로로 노출된다.

```
(A) 웹 UI: 실시간 push 없음. UI가 GetPendingSuggestions RPC로 폴링하여 표시.
    (suggestion_updated 실시간 채널 폐기 — redis-keys.md §4)

(B) 메신저(정보성 알림): Redis PUBLISH omnihub:event:notify:dispatch
    { "target_user_id": "owner", "message": "[자동화 제안] 매일 밤 11시 거실 소등 규칙..." }
    승인은 웹 UI에서만(메신저는 통지 전용).
```

사용자가 승인하면 Agent가 `automation_rules` SQLite에 즉시 등록 후 Scheduler에 통보한다.

```
승인 API: POST /api/v1/automation/suggestions/{id}/approve
  → automation_rules INSERT (status="active", source="predicted")
  → Redis PUBLISH omnihub:event:automation:rules_updated
  → Scheduler가 새 cron 규칙 수신 및 등록
```

거절 시 `pending_suggestions` 레코드를 `rejected` 상태로 전환한다. 기동 시 `startup_cleanup()`이 만료(`expires_at < now`) 또는 `rejected` 상태의 레코드를 삭제한다. 동일 패턴의 4주간 재제안 차단 로직은 현재 미구현 상태이며, 향후 버전에서 추가 예정이다.

---

## 6. DB 스키마 변경

### automation_rules (기존 테이블 컬럼 추가)

```sql
ALTER TABLE automation_rules ADD COLUMN source TEXT DEFAULT 'user';
-- 'user' | 'predicted'
```

### pending_suggestions (신규 테이블)

```sql
CREATE TABLE pending_suggestions (
    id          TEXT PRIMARY KEY,
    created_at  TEXT NOT NULL,
    pattern_json TEXT NOT NULL,   -- 패턴 쿼리 결과 JSON
    suggestion_text TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending',  -- pending | approved | rejected
    expires_at  TEXT NOT NULL    -- 보존 기간 → DESIGN.md D6 참조
);
```

---

## 7. 분석 주기 및 부하

| 항목 | 값 |
|---|---|
| 분석 주기 | 매주 일요일 23:00 KST (Scheduler cron) |
| 분석 대상 기간 | 최근 14일 (2주) |
| 최대 제안 수 | 회당 5개 (freq 상위) |
| DuckDB 쿼리 예상 시간 | < 1초 (device_state_log 1년 기준 ~수백만 행, 컬럼형 압축) |
| LLM 호출 | 패턴당 1회 (automation_graph) |

---

## 8. 의사결정 사항 및 미결 사항

* **가족 구성원별 패턴 분리 여부 (확정)**: **세대(Household) 단위 통합 감지** 방식을 유지한다. 스마트홈 공동 공간의 라이프스타일 특성 및 데이터 볼륨(Sample size) 확보 용이성을 고려하여, 세대 내 모든 사용자의 조작 이력을 통합하여 분석하고 공동의 자동화 규칙으로 제안한다.
* **`device_state_log` 스키마 갱신 (확정)**: `device_state_log`에 `source` 컬럼(`user` | `rule`) 추가 및 반영 완료 ([db-schema.md](db-schema.md) 연동).
* **연속 동작 패턴 (A → B 시퀀스) 감지 (미결)**: v2로 이연하여 장기 기능으로 검토한다.
