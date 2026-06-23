# 서비스 간 메시지 흐름도

> 정본은 `ipc-contracts.md`(gRPC)·`redis-keys.md`(채널)이며, 이 문서는 그 내용을 도식으로 요약한 파생 문서다. 계약 변경 시 이 문서도 함께 갱신한다.

## 1. gRPC — 동기 RPC 호출 (서비스 4개 · RPC 20개)

화살표 방향 = 호출 방향(클라이언트 → 서버).

```mermaid
flowchart LR
    BR["브라우저 / 앱"] -->|"REST / WS"| TYK["Tyk"] --> GW
    MSG["메신저"] -->|"S2S"| GW

    GW["svc-gateway (Go)"]
    AG["svc-agent (Python·LLM)"]
    MAT["svc-matter (Node)"]
    SCH["svc-scheduler (Go)"]
    ET["svc-ext-tools"]

    GW -->|"AgentService (10 RPC)<br/>Chat (stream)<br/>자동화 CRUD 프록시:<br/>List·Create·Update·Toggle·Delete<br/>제안: GetPending·Approve·Reject"| AG
    GW -->|"MatterService (직접 호출)<br/>InvokeCommand (UI 수동 제어)<br/>Commission · OpenCommissioningWindow<br/>GetNodes · GetNodeState · RemoveNode"| MAT
    AG -->|"MatterService (도구 실행)<br/>InvokeCommand · WriteAttribute<br/>GetNodeState · GetNodes"| MAT
    AG -->|"GatewayService (2 RPC)<br/>GetHomeProfile · AssignDevice"| GW
    AG -->|"ExtToolsService (1 RPC)<br/>CallTool"| ET
    SCH -->|"AgentService<br/>GetScheduledRules (부팅 시 1회)"| AG
    X["확장 (kma 등)"] -->|"relay: register · heartbeat<br/>도구 호출 위탁"| ET
```

요점:

- **대화 경로**: 브라우저 → Tyk → Gateway → Agent `Chat`(서버 스트리밍). Agent가 도구 실행으로 Matter·ExtTools를 호출하고 토큰을 Gateway 경유 WS로 릴레이.
- **UI 수동 제어**: Gateway가 Matter `InvokeCommand`를 **직접** 호출(caller="user" 주입, Agent/LLM 미경유 — LLM 다운 시에도 동작).
- **역방향 gRPC**는 Agent→Gateway 둘뿐(`GetHomeProfile`, `assign_device` 도구의 `AssignDevice`).
- Scheduler→Agent는 부팅 시 `GetScheduledRules` 1회, 이후에는 `rules_updated` 이벤트로 리로드.

## 2. Redis Pub/Sub — 비동기 이벤트

왼쪽 = 발행자, 가운데 = 채널(`omnihub:` 프리픽스 생략), 오른쪽 = 구독자.

```mermaid
flowchart LR
    subgraph PUB["발행자"]
        MATp["svc-matter"]
        GWp["svc-gateway"]
        SCHp["svc-scheduler"]
        AGp["svc-agent"]
        ETp["svc-ext-tools (relay 대행)"]
    end

    subgraph CH["Redis 채널"]
        C1(["event:device:attribute_changed"])
        C12(["event:device:availability"])
        C10(["event:device:matter_event"])
        C11(["event:device:queued_result"])
        C2(["event:device:catalog · node_removed"])
        C3(["event:device:commissioning_result"])
        C4(["event:home:profile_updated"])
        C5(["event:home:presence_updated"])
        C6(["event:automation:trigger_fired"])
        C7(["event:automation:rules_updated"])
        C8(["notify:dispatch — normal: event / critical: STREAM"])
        C13(["event:home:ws_active_changed"])
        C9(["event:ext:kma:current/forecast_updated"])
    end

    subgraph SUB["구독자"]
        AGs["svc-agent"]
        GWs["svc-gateway"]
        SCHs["svc-scheduler"]
        MSGs["메신저 어댑터"]
    end

    MATp -.-> C1 & C2 & C3 & C10 & C11 & C12
    GWp -.-> C4 & C5 & C13
    SCHp -.-> C6
    AGp -.-> C7 & C8
    ETp -.-> C9

    C1 -.->|"HomeContext 갱신 + event 트리거 평가"| AGs
    C1 -.->|"WS 상태 push"| GWs
    C12 -.->|"가용상태 3-상태 → HomeContext 격리(offline 차단·sleeping 큐)"| AGs
    C10 -.->|"Matter Event 전량 패스스루 → evt: 트리거·DuckDB 적재"| AGs
    C11 -.->|"ICD 큐잉 실패 → 이력 보정·통지"| AGs
    C2 -.->|"기기 목록 동기화"| AGs
    C3 -.->|"커미셔닝 결과 WS push"| GWs
    C4 -.->|"프로필 캐시 self-heal"| AGs
    C5 -.->|"presence 캐시 + home 트리거 평가"| AGs
    C6 -.->|"시간형 트리거 → 룰 실행"| AGs
    C7 -.->|"스케줄 리로드"| SCHs
    C8 -.->|"알림 발송 {target_user_id, message, severity}"| MSGs
    C8 -.->|"웹 토스트(활성 WS, N6)"| GWs
    C13 -.->|"WS-active 전환 → 보류 normal flush(N6)"| MSGs
    C9 -.->|"ext 트리거 평가 · 날씨 캐시"| AGs
```

요점:

- **자동화 트리거 이원화**: 시간형(`cron|datetime|rrule`)은 Scheduler가 `trigger_fired` 발행, 이벤트형(`event`/`absence`)은 Agent가 `attribute_changed`·`presence_updated`를 구독해 자체 평가.
- **알림 출구(severity가 substrate를 가름, D23-4 N5)**: notify 룰·direct_control 결과 통지·`send_notification` 도구 모두 `notify:dispatch`로 발행하되, **normal → `event:notify:dispatch`(pub/sub, best-effort)** / **critical → `stream:notify:dispatch`(durable Stream, consumer-group ack/redeliver)**. 메신저 어댑터는 둘 다 소비(`integration-messengers.md §2.7`).
- **확장은 Redis 직접 접근 불가**: kma 등 확장의 이벤트는 ext-tools relay가 대행 발행(D20, `extension-lifecycle.md §5`).
- 시스템 상태 키(`sys:health:{service}`, `sys:service_manifest` 등)는 Pub/Sub 흐름이 아니어서 도식에서 제외.
