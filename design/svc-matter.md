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

기존의 16개 클러스터에서 스마트 가전, 에너지 제어, 정밀 공기질 케어 및 일회용 게스트 출입 관리를 위해 **총 21개 클러스터**로 범위를 전격 확장하여 지원한다.

| 클러스터 ID | 이름 | 지원 기능 및 OmniHub 연계 시나리오 |
|---|---|---|
| 6 | OnOff | on, off, toggle (기본 스위치 제어) |
| 8 | LevelControl | moveToLevel (0~254) (디밍 및 밝기 조절) |
| 768 | ColorControl | moveToHue, moveToSaturation, moveToColorTemperature |
| 513 | Thermostat | occupiedCoolingSetpoint, occupiedHeatingSetpoint 읽기/쓰기 |
| 514 | FanControl | fanMode 설정 |
| 516 | ThermostatUserInterfaceConfiguration | 잠금 설정 |
| 1024 | OccupancySensing | occupancy 구독 (실시간 재실 감지) |
| 1026 | TemperatureMeasurement | measuredValue 구독 (실내 온도 감시) |
| 1029 | RelativeHumidityMeasurement | measuredValue 구독 (실내 습도 감시) |
| 1030 | IlluminanceMeasurement | measuredValue 구독 (조도 모니터링) |
| 1280 | IasZone | zoneStatus 구독 (도어/모션/연기 감지 및 누수 1차 감지) |
| 257 | DoorLock | lockState 구독, LockDoor/UnlockDoor, **User/Credential 추가/삭제/스케줄 제어 (임시 패스 구현)** |
| 259 | WindowCovering | currentPositionLiftPercentage, UpOrOpen/DownOrClose |
| 64636 | AirQuality | airQuality 구독 (공기질 단순 등급 모니터링) |
| 1067 | CarbonDioxideConcentrationMeasurement | measuredValue 구독 |
| 91 | PowerSource | batPercentRemaining, wiredCurrentType 구독 |
| **144 (0x0090)** | **Electrical Power Measurement** | **Active Power, Voltage, Current 실시간 계측 (스마트 절전 Smart Eco-Saver 연계)** |
| **96 (0x0060)** | **Operational State** | **Counting Down Time, 완성 단계(Complete) 구독 (세막기/건조기 완료 가사 비서 연계)** |
| **129 (0x0081)** | **Valve Configuration & Control** | **Valve Open/Close, AutoCloseTime 설정 (침수 감지 시 메인 급수 차단 연계)** |
| **681 (0x02a9)** | **PM2.5 Concentration Measurement** | **MeasuredValue 실시간 미세먼지 입량 구독 (실내 공기질 집중 케어 모드 연계)** |
| **682 (0x02aa)** | **PM10 Concentration Measurement** | **MeasuredValue 실시간 미세먼지 입량 구독 (실내 공기질 집중 케어 모드 연계)** |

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

## gRPC UDS 커넥션 복구 (R24)

Matter Service 크래시 및 재기동 시 gRPC Client(Agent/Gateway) 측에서 Broken Pipe가 발생할 수 있다.

**예방책:** gRPC Client 초기화 시 재연결 백오프 및 자동 복구 정책(`serviceConfig` retry policy)을 채널 매개변수로 주입한다. 소켓 재생성 시 Stub 레벨에서 투명하게 자가 복구한다.

---

## DM7 — 향후 기기 추가에 대응하는 동적 카탈로그 디스커버리 (Dynamic Discovery Strategy)

`matter.js` 생태계의 성장에 따라 향후 Matter 표준에 신규 디바이스 타입(예: 로봇청소기, 충전기 등)이 지속적으로 추가될 때 백엔드/프론트엔드 코드의 대대적인 수정이나 재컴파일 없이 기기를 즉시 지원하기 위해 **동적 메타데이터 주입 패턴 (Metadata-driven Dynamic Integration)**을 준수한다.

### 1. 런타임 기기 기능 탐색 (Dynamic Introspection)
*   Matter Service는 새로운 기기를 페어링하거나 기동할 때, 기기 종류를 하드코딩해서 분류하지 않는다.
*   `matter.js` 런타임 API를 통해 각 Endpoint가 탑재한 **(1) 클러스터 ID 목록, (2) 속성 명세(Attribute Schema), (3) 디바이스 피처 맵(Feature Map)**을 런타임에 동적으로 직접 읽어낸다.
*   이 탐색된 메타데이터를 구조화하여 `CatalogEvent`로 Redis 및 Agent에 고스란히 전파한다.

### 2. 스키마 무관여 상태 캐싱 (Agnostic State Caching)
*   Redis 공유 상태 캐시(`omnihub:device:(node_id):(ep):state`)에 특정 속성명을 문자로 하드코딩 적재하지 않고, **`cl:(cluster_id):(attribute_id)` $\rightarrow$ `value`** 또는 동적 규격 문자열로 범용 저장한다. 
*   이로써 백엔드는 어떤 외계 클러스터나 속성이 들어와도 데이터베이스 스펙 수정 없이 동일한 해시 구조체로 유연하게 캐싱 및 릴레이할 수 있다.

### 3. 메타데이터 기반 LLM 및 UI 렌더링 (Metadata-driven Prompt & UI)
*   **Agent (LLM 추론)**: Agent는 DB에 정의된 디바이스 타입을 대조하는 것이 아니라, 디바이스가 런타임에 소유한 **클러스터 ID 및 Feature의 활성 유무**를 읽어 들여 "이 기기는 디밍이 가능한 조명이다" 혹은 "에너지 모니터링이 되는 콘센트다"라는 지식을 **HomeContext 메타데이터 해석기**를 통해 온디맨드로 인지하여 LLM 시스템 프롬프트에 주입한다.
*   **Vite Web UI (동적 컴포넌트 조립)**: 프론트엔드 역시 기기별 정적 컴포넌트를 그리지 않고, 해당 기기의 Endpoint가 가진 **클러스터 속성 목록을 매핑**하여 `OnOff`(스위치 버튼), `LevelControl`(밝기 슬라이더), `PowerMeasurement`(에너지 모니터링 그래프) 등의 단위 UI 위젯을 동적으로 조합(Composite Layout)하여 렌더링한다.

이 동적 디스커버리 구조를 확립함으로써, OmniHub는 향후 매터 스펙 고도화 시 **단 한 줄의 코드 수정 없이 신규 가전 및 센서를 즉각 연동하고 실시간 상태를 감시**할 수 있는 강력한 무한 확장성을 획득한다.

