# Matter Hub 서비스 설계

> 최종 업데이트: 2026-05-26  
> 기술 스택: Node.js · matter.js v0.17.0 · gRPC Server · Redis Publisher  
> 관련 문서: [ipc-contracts.md](ipc-contracts.md), [db-schema.md](db-schema.md)

---

## 역할

Matter 프로토콜 기기와의 직접 통신을 전담한다.
- **gRPC 서버**: Agent/Gateway의 기기 제어 명령 수신
- **Redis Publisher**: 기기 상태 변경 이벤트 발행 + Redis 공유 캐시 갱신

---

## DM1 — Controller 초기화 & Storage

| 항목 | 결정 |
|---|---|
| 라이브러리 | `@matter/*` v0.17.0 (`^0.17.0` caret 범위로 마이너/패치 호환) |
| Storage | SQLite 백엔드 디스크 스토리지 (`matter.db`) |
| 기동 | `ServerNode.create()` 후 커미셔닝된 노드 목록 복원 |
| DB 백업 | 매일 03:00 `sqlite3 matter.db ".backup /backup/matter-YYYYMMDD.db"` · 7일 보존 (R09) |

---

## DM2 — Commissioning 흐름

Gateway가 기기 등록 요청을 받으면 MatterService gRPC를 호출한다.

```
Gateway: POST /devices/commission { pairing_code }
  → MatterService.Commission(CommissionRequest) gRPC
  → matter.js 기기 탐색 및 페어링 수행
  → 완료 시 Redis PUBLISH:
      omnihub:event:matter:commissioning_result
      → CommissioningResultEvent { success, node_id, reason }
  → 동시에:
      Redis HSET omnihub:unassigned_devices [node_id] [catalog_json]
      Redis PUBLISH omnihub:event:matter:catalog
      → CatalogEvent { node_id, info, online, endpoints[] }

assign_device 완료 시:
  Redis HDEL omnihub:unassigned_devices [node_id]
```

`CommissionResponse.ok`는 즉시 ACK(페어링 시작 확인)이며, 실제 결과는 Redis 이벤트로 비동기 수신한다.

---

## DM3 — 지원 클러스터 범위

총 16개 클러스터를 지원한다.

| 클러스터 ID | 이름 | 지원 기능 |
|---|---|---|
| 6 | OnOff | on, off, toggle |
| 8 | LevelControl | moveToLevel (0~254) |
| 768 | ColorControl | moveToHue, moveToSaturation, moveToColorTemperature |
| 513 | Thermostat | occupiedCoolingSetpoint, occupiedHeatingSetpoint 읽기/쓰기 |
| 514 | FanControl | fanMode 설정 |
| 516 | ThermostatUserInterfaceConfiguration | 잠금 설정 |
| 1024 | OccupancySensing | occupancy 구독 |
| 1026 | TemperatureMeasurement | measuredValue 구독 |
| 1029 | RelativeHumidityMeasurement | measuredValue 구독 |
| 1030 | IlluminanceMeasurement | measuredValue 구독 |
| 1280 | IasZone | zoneStatus 구독 (도어/모션/연기 감지) |
| 257 | DoorLock | lockState 구독, LockDoor/UnlockDoor |
| 259 | WindowCovering | currentPositionLiftPercentage, UpOrOpen/DownOrClose |
| 64636 | AirQuality | airQuality 구독 |
| 1067 | CarbonDioxideConcentrationMeasurement | measuredValue 구독 |
| 91 | PowerSource | batPercentRemaining, wiredCurrentType 구독 |

제어/센서 클러스터가 전혀 없는 Root Node(endpoint 0)는 Agent HomeContext 주입 대상에서 영구 필터링한다 (LLM 토큰 절약).

---

## DM4 — 속성 구독 & 이벤트 발행

기기 속성 변화 콜백 감지 시 다음 두 가지를 원자적으로 실행한다.

```
속성 변화 감지 (matter.js 콜백)
  ① Redis HSET omnihub:device:(node_id):(ep):state
       [cl:(attribute)] → raw_value
     (공유 캐시 갱신 — 최신 정합 상태 보장)

  ② Redis PUBLISH omnihub:event:matter:attribute_changed
       AttributeChangedEvent { ts, node_id, ep, cl, attribute, value }
     (Agent AutomationEngine 트리거)
```

**순서 보장:** HSET 먼저, PUBLISH 이후. Agent가 이벤트 수신 후 `HGETALL`로 캐시를 읽으면 항상 최신 상태를 얻는다.

---

## DM5 — gRPC 서비스 메서드

소켓 경로: `/var/run/omnihub/matter-grpc.sock`

전체 proto 정의는 [ipc-contracts.md §4](ipc-contracts.md) 참조.

| 메서드 | 요청 | 응답 | 설명 |
|---|---|---|---|
| `Commission` | `CommissionRequest` | `CommissionResponse` | 신규 기기 페어링 시작 |
| `InvokeCommand` | `InvokeCommandRequest` | `InvokeCommandResponse` | 기기 명령 실행 |
| `WriteAttribute` | `WriteAttributeRequest` | `WriteAttributeResponse` | 기기 속성 직접 쓰기 |
| `GetNodeState` | `GetNodeStateRequest` | `GetNodeStateResponse` | 특정 노드 실시간 상태 조회 |
| `GetNodes` | `GetNodesRequest` | `GetNodesResponse` | 전체 커미셔닝 노드 목록 |
| `RemoveNode` | `RemoveNodeRequest` | `RemoveNodeResponse` | 기기 삭제 (Decommission) |

### 타임아웃 (D8 기준)

| 호출 경로 | 타임아웃 | 초과 시 gRPC Status |
|---|---|---|
| Agent → MatterService.InvokeCommand | 5초 | `UNAVAILABLE` |
| Agent → MatterService.WriteAttribute | 5초 | `UNAVAILABLE` |

초과 시 Agent는 LLM에 에러를 반환하고, 사용자에게 "기기 응답 없음"을 안내한다.

---

## DM6 — 기기 카탈로그 구조

커미셔닝 완료 시 Matter Service가 기기 구조를 `CatalogEvent`로 발행한다.

```json
{
  "node_id": "node-0001",
  "info": {
    "vendor_name": "Acme",
    "product_name": "Smart Bulb",
    "firmware_version": "1.2.3",
    "serial_number": "SN001"
  },
  "online": true,
  "endpoints": [
    {
      "ep": 0,
      "device_type": 22,
      "clusters": []
    },
    {
      "ep": 1,
      "device_type": 256,
      "clusters": [
        {
          "cl": 6,
          "commands": ["on", "off", "toggle"],
          "writable_attributes": []
        },
        {
          "cl": 8,
          "commands": ["moveToLevel"],
          "writable_attributes": [
            {
              "attribute": "currentLevel",
              "type": "uint8",
              "min": 0,
              "max": 254,
              "unit": ""
            }
          ]
        }
      ]
    }
  ]
}
```

Agent는 CatalogEvent를 수신하여 `HomeContext.unassigned_devices`에 추가한다. 사용자가 UI에서 할당을 완료하면 Gateway가 `omnihub:event:gateway:profile_updated`를 발행하고, Agent가 해당 기기를 `HomeContext.devices`로 이동한다.

---

## 기동 & 서비스 디스커버리

Matter Service는 확장 서비스로서 기동 시 Manifest를 Redis에 등록한다.

```json
{
  "name": "matter",
  "version": "1.0.0",
  "sockets": {
    "grpc": "/var/run/omnihub/matter-grpc.sock"
  },
  "tools": [],
  "events": [
    "omnihub:event:matter:attribute_changed",
    "omnihub:event:matter:catalog",
    "omnihub:event:matter:node_removed",
    "omnihub:event:matter:commissioning_result"
  ],
  "context_contributions": {},
  "logging": { "enabled": false }
}
```

---

## gRPC UDS 커넥션 복구 (R24)

Matter Service 크래시 및 재기동 시 gRPC Client(Agent/Gateway) 측에서 Broken Pipe가 발생할 수 있다.

**예방책:** gRPC Client 초기화 시 재연결 백오프 및 자동 복구 정책(`serviceConfig` retry policy)을 채널 매개변수로 주입한다. 소켓 재생성 시 Stub 레벨에서 투명하게 자가 복구한다.
