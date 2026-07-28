# Matter Hub 서비스 설계

> 기술 스택: Node.js · matter.js 0.17.x · gRPC Server · Redis Publisher  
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
| 라이브러리 | `@matter/*` + `@project-chip/matter.js` (**0.17.x 라인**) |
| 버전 범위 (**버전 정본**) | `^0.17.1` = `>=0.17.1 <0.18.0` (0.17.1부터 test PAA 인증서 기본 허용 동작 필요). 패치 릴리스(0.17.2 등)는 범위 내 **자동 포함 → 문서 무수정**. 정확 해석 버전은 `package-lock.json`이 보유. **타 문서는 정확 패치를 표기하지 않고 "0.17.x 라인"으로만 참조하며, 이 행만 마이너·메이저 업그레이드 시 갱신한다.** (D24 실현 가능성 대조: M1~M8 API 전건 `~/Documents/matter.js` 로컬 체크아웃 `0.0.0-git`에 file:line 실재 확인 — 검증 심볼은 모두 안정 API 영역이라 `^0.17.1` 핀과 정합. 정확 태그 대조는 릴리스 설치 시 package-lock 기준.) |
| 컨트롤러 API | `CommissioningController` (`@project-chip/matter.js`) |
| Storage | SQLite 백엔드 디스크 스토리지 (`matter.db`) |
| 기본 저장 디렉토리 | `/var/lib/omnihub` (재부팅 시 소실을 방지하는 영속 데이터 FHS 표준 경로) |
| 로컬 개발 폴백 | `~/.omnihub` (홈 디렉토리 하위의 영구 보존용 샌드박스 경로) |
| 기동 | `CommissioningController.start()` 후 기존 commissioned 노드 복원 및 attribute subscription 재설정 |
| DB 백업 | 매일 03:00 `sqlite3 /var/lib/omnihub/matter.db ".backup /backup/matter-YYYYMMDD.db"` · 7일 보존 (R09) |

### 버전 관리 정책

matter.js는 스펙 진화 속도가 빠르므로 업그레이드 시 다음을 확인한다.

| 업그레이드 유형 | 절차 |
|---|---|
| **패치** (`0.17.x`, 예: 0.17.2) | 버전 정본 범위 내 자동 허용. 별도 검토·문서 수정 불필요 |
| **마이너** (`0.18+`) | CHANGELOG에서 `CommissioningController` / `@project-chip/matter.js` deprecation·제거 항목 확인 후 수동 버전 고정 갱신 |
| **메이저** | 컨트롤러 API 전면 재검토. DM1~DM5 영향 범위 사전 분석 필수 |

**현재 모니터링 대상 (0.18 예고):**
- `DecodedDataReport`, `DecodedAttributeReport*` 등 내부 타입이 `@project-chip/matter.js/cluster`로 이동 예정 → OmniHub 직접 사용 없으므로 영향 없음
- `CommissioningController` 자체는 0.18 제거 일정 미확정. 차기 마이너 업그레이드 시 재확인 필요

*   **스토리지 디렉토리 자동 탐색 로직**:
    1. 환경 변수 `OMNIHUB_VAR_DIR`이 주입되었다면 최우선으로 해당 디렉토리에 스토리지를 설정합니다.
    2. 환경 변수가 없을 때 기본 경로인 `/var/lib/omnihub`에 대해 쓰기 권한을 실제로 탐침(probe)합니다. 구체적으로는 디렉토리를 생성(`fs.mkdirSync`)한 뒤 임시 파일(`path.join(dir, '.write_test')`)을 `fs.writeFileSync`로 생성하고 즉시 `fs.unlinkSync`로 삭제하여 쓰기 가능 여부를 확인합니다.
    3. 만약 권한이 부족하여 쓰기가 실패할 경우(로컬 개발 등 일반 계정 구동 시), 자동으로 사용자 홈 디렉토리 하위의 `~/.omnihub`을 생성하여 폴백 사용함으로써 영구 보존성을 유지합니다.
*   **gRPC 통신 방식**:
    - **운영 기본 = TCP**: docker-compose(.full).yml의 전 서비스가 `OMNIHUB_MATTER_GRPC: "matter:50053"`로 핀하여 운영은 TCP service-name:port(컨테이너 네트워크)로 통신합니다. 영구 데이터(`/var/lib/omnihub`)와 물리 격리된 컨테이너 네트워크로 서비스 간 격리합니다.
    - **UDS 폴백 존재**: `OMNIHUB_MATTER_GRPC` 미설정 시 코드는 UDS 소켓(`{RUNTIME_DIR}/matter-grpc.sock`)을 기본 엔드포인트로 폴백합니다(`resolveGrpcEndpoint`, index.js:106-117). UDS 모드에서는 바인드 전 잔존 소켓 `unlink` 후 권한 `chmod 0770`을 적용합니다(index.js:1050-1064). `"unix:/path"`=UDS, `"host:port"`=TCP로 해석됩니다.

---

## 개발 환경 구성

### 테스트 환경 전략

macOS는 loopback(`lo0`) 인터페이스에서 mDNS 멀티캐스트를 지원하지 않는다. 따라서 OmniHub 컨트롤러와 가상 Matter 기기를 동일 macOS 호스트에서 실행하면 commissioning 이후 operational discovery(기기 재연결)가 실패한다. 실제 네트워크 인터페이스(`en0` WiFi 등)를 통한 mDNS는 정상 작동하므로, 가상 기기를 별도 Linux 장치에서 실행하면 된다.

> **제약:** mDNS는 link-local 멀티캐스트이므로 라우터 경계를 넘지 않는다. macOS 개발 환경에서 Linux 가상 기기는 반드시 **같은 LAN 서브넷** 내에 있어야 한다.

> **배포 네트워크(정본=`DESIGN.md D12` "환경별 분기"):** dev compose는 matter를 `core-net` bridge에 두고 컨테이너 matter-sim과 통신(OrbStack Linux VM 내부 bridge는 멀티캐스트 지원 — host network 불요). **프로덕션(Linux)은 `network_mode: host`**(실 WiFi LAN mDNS+IPv6 link-local L2 도달, WiFi라 macvlan 불가) — `docker-compose.prod.yml` override. host와 bridge가 상호배타라 **core-net 상실 → Redis는 `127.0.0.1:6379` loopback 발행(격리 의도적 완화)·gateway/agent는 `host.docker.internal:50053`로 matter 도달·matter-sim 제외**. macOS Docker의 host network는 VM 네트워크라 Mac 물리 LAN에 못 닿아 mac에선 실기기 테스트 불가(sim으로 충족).

| 단계 | 컨트롤러 | Matter 기기 | mDNS 경로 |
|---|---|---|---|
| macOS 개발 | macOS | 같은 LAN의 Linux 장치 | `en0`/`en1` (WiFi/Ethernet) — 정상 |
| Linux 통합 테스트 | Linux | 동일 호스트 또는 Docker `--network=host` | loopback 또는 실제 인터페이스 |
| 프로덕션 | Linux | 실물 Matter 기기 | 실제 네트워크 인터페이스 |

Linux 가상 기기 장치에서 Matter UDP 포트 허용:
```bash
sudo ufw allow 5540/udp
```

### 환경변수

코드에 개발 환경 설정을 하드코딩하지 않는다. 아래 환경변수로 실행 모드를 제어한다.

| 환경변수 | 기본값 | 설명 |
|---|---|---|
| `OMNIHUB_VAR_DIR` | `/var/lib/omnihub` → `~/.omnihub` fallback | storage 디렉토리 |
| `MATTER_REGULATORY_COUNTRY` | `XX` | 규제 국가 코드 (프로덕션: `KR` 등) |
| `MATTER_ACCEPT_TEST_CERTS` | `true` | 테스트 PAA 인증서 허용 (프로덕션: `false`) |
| `MATTER_DISABLE_BLE` | `true` | BLE commissioning 비활성화 |
| `MATTER_STORAGE_DRIVER` | `sqlite` | storage driver (`sqlite` / `file` / `memory`) |

> **BLE 비활성 커버리지 한계 (D23-1 M8):** `MATTER_DISABLE_BLE=true`(기본)에서는 **IP로 이미 도달 가능한 기기만 커미셔닝**된다(개발/테스트의 네트워크 상주 가상 기기, on-network commissioning). BLE로 Wi-Fi/Thread 자격증명을 주입해야 하는 **신규 Thread/Wi-Fi 기기**는 커미셔닝 불가다. 프로덕션에서 실물 신규 기기를 페어링하려면 `MATTER_DISABLE_BLE=false` + 호스트 BLE 접근 권한이 필요하다.

---

## DM2 — Commissioning 및 Multi-Admin 양방향 흐름

Gateway가 기기 등록 및 타 플랫폼 공유 요청을 처리하는 흐름을 통합 규격화합니다.

### 1. 신규 기기 및 타 플랫폼 등록 기기 추가 (동일 gRPC 바인딩 - 양방향 지원)
- **최초 등록 및 타 플랫폼(Apple/Google) 공유 기기 연동**은 모두 완전히 동일한 gRPC 단일 API 경로를 타고 대칭적으로 네이티브 작동합니다.
- 사용자가 Apple/Google Home 앱에서 [기기 공유]를 눌러 획득한 임시 페어링 코드를 OmniHub UI에 입력하면, Gateway가 동일하게 `MatterService.Commission`을 호출하여 세컨드 어드민(Second Admin)으로 정밀 안착을 완성합니다.

> **OmniHub 모바일 앱 직접 프로비저닝 (2026-06-18 확정):** 사용자가 별도 Apple/Google Home 앱을 거치지 않도록, **OmniHub 모바일 앱이 플랫폼 Matter 커미셔닝 API(iOS MatterSupport / Android Home Mobile SDK)로 신규 기기의 네트워크 설정(BLE → Wi-Fi/Thread 프로비저닝)을 직접 처리**한다. 프로비저닝 후 플랫폼이 앱에 넘긴 credential 을 **`POST /api/devices/commission` 경로**로 Gateway에 전달한다 → matter.js가 **IP로 세컨드 어드민 커미셔닝**. **matter.js는 IP 전용을 유지**(§83 `MATTER_DISABLE_BLE`)하며, BLE/네트워크 프로비저닝은 앱/플랫폼이 담당하므로 §83의 "BLE 신규 Wi-Fi/Thread 기기 커미셔닝 불가" 한계가 **앱 경유로 해소**된다. 커미셔닝은 **`omnihub:resident`**(2026-06-22 critical→resident 하향, svc-gateway 라우트표·auth.md §2.5)라 모바일은 **별도 critical 승급 없이** 수행한다(BLE/네트워크 프로비저닝은 네이티브 담당, 인가 승급은 불요). 결과는 `commissioning_result` WS 푸시(frontend §10).

> **⚠️ 플랫폼 credential 계약 정정 (2026-07-28 확정 — 구 "앱이 window 개방" 서술 폐기):** 위 문단의 구 서술은 *"프로비저닝 후 앱이 기기에 commissioning window 를 열어 임시 pairing code 를 얻는다"* 였다. **이는 사실과 다르다.** iOS MatterSupport 와 Android Play Services 모두 **3P 에코시스템 위임을 위해 플랫폼이 credential 을 직접 앱에 건네준다** — 앱이 window 를 열 필요가 없다. 따라서 구 §47 "플랫폼 SDK 가 window 개방·코드 추출을 허용하는가" 리스크는 **해소가 아니라 애초에 성립하지 않는 전제**였다. 대신 **플랫폼별로 credential 의 *종류* 자체가 다르다**는 것이 진짜 설계 축이다.
>
> | 플랫폼 | 앱이 OS 에서 받는 값 | 서버 전달 형태 |
> |---|---|---|
> | **iOS** (`MatterSupport`) | `commissionDevice(in:onboardingPayload:commissioningID:)` 의 `onboardingPayload` — 기기 원본 setup payload 문자열 | `pairing_code` (불투명 문자열, 그대로 전달) |
> | **Android** (Play Services `CommissioningService`) | `onCommissioningRequested(metadata)` — `passcode`(정수) · `networkLocation.{ipAddress, port}` · `deviceDescriptor.{vendorId, productId, deviceType}` | `passcode` + `ip` + `port` (+ 선택 `vendor_id`/`product_id`) |
>
> **Android 는 discriminator 를 주지 않는다.** 매뉴얼 페어링 코드는 `discriminator + passcode + Verhoeff 체크디짓`(21자리면 VID/PID 추가)의 합성물이라 **passcode 만으로 조립이 불가능**하다. 즉 Android credential 은 `pairing_code` 필드로 **표현 자체가 불가능**하며, 별도 필드군이 강제된다. Play Services multi-admin 문서(*"Your commissioner gets called after the Google fabric is added to the device, then the Matter commissioning window is re-opened"*)와 Google 공식 샘플앱(`AppCommissioningService.kt` → `awaitEstablishPaseConnection(deviceId, ip, port, passcode)` — discriminator 미사용)이 근거다.
>
> **matter.js 대응 (0.17.1 실측):** Android 경로는 `discovery.knownAddress = { ip, port }` 로 1:1 매핑된다. `MatterController.commission()` 은 `knownAddress` 가 있으면 **discovery 를 건너뛰고** 그 주소로 직접 PASE→NOC 를 수행하며, 이때 `identifierData` 는 무시된다(=discriminator 불요). 단 **폴백이 없다** — IP 도달 실패 시 mDNS 재시도는 서버가 직접 2차 호출로 구현한다(`identifierData: {vendorId, productId}` → 없으면 `{}`).
>
> **IP 제약:** link-local(`fe80::/10`)·IPv6 zone suffix(`%30`)는 **앱이 제거·생략**한다. zone id 는 단말 내부 interface index 라 다른 호스트인 서버에서 재사용 불가. 사용할 IP 가 없으면 앱은 주소를 생략하고 서버 mDNS 폴백에 맡긴다.

```
Gateway: POST /devices/commission (credential = pairing_code | passcode+ip+port)
  → Gateway 가 commission_id(UUID) 생성
  → MatterService.Commission(CommissionRequest{ commission_id, credential }) gRPC
  → Matter: SET omnihub:state:device:commission:{id} = {status:"pending"} (TTL 10m)
  → Matter: 즉시 ACK 반환 (CommissionResponse.ok)
  → Gateway: HTTP 202 { commission_id, status:"commissioning_started" }

  → matter.js 기기 탐색 및 페어링 수행 (최대 60초)
  → 완료 시:
      SET omnihub:state:device:commission:{id} = {status:"ready"|"failed", node_id, reason}
      Redis PUBLISH omnihub:event:device:commissioning_result
      → CommissioningResultEvent { success, node_id, reason, commission_id }
  → 성공 시 동시에:
      Redis HSET omnihub:state:device:unassigned [node_id] [catalog_json]
      Redis PUBLISH omnihub:event:device:catalog
      → CatalogEvent { node_id, info, availability, endpoints[] }

assign_device 완료 시:
  Redis HDEL omnihub:state:device:unassigned [node_id]
```

`CommissionResponse.ok`는 즉시 ACK(페어링 시작 확인)이며, 실제 결과는 Redis 이벤트로 비동기 수신한다.

*   **페어링 타임아웃 및 실패 감지 (자체 통제 - 확정)**:
    - Matter Service는 페어링(`matter.js` Commissioning) 시작 시 최대 **60초**의 strict한 내부 타임아웃 타이머를 구동합니다.
    - 60초 이내에 페어링 프로토콜이 성공하지 못하거나 기기 오류가 발생하면 즉시 세션을 강제 중단하고 Redis `omnihub:event:device:commissioning_result` 채널로 `success = false`, `reason = "TIMEOUT"` (혹은 구체적인 예외 사유)를 `PUBLISH`합니다.
    - 이를 통해 타 서비스(Gateway/Agent)는 개별 타이머 관리 없이 Matter Service의 명시적 비동기 이벤트를 일관되게 신뢰하여 사용자 UI에 즉각 피드백을 전달합니다.

### 1-1. commission_id 상관관계 및 단일 in-flight (2026-07-28 확정)

**문제:** 구 계약은 `CommissioningResultEvent` 에 요청 식별자가 없어 ① 동시 커미셔닝 시 어느 요청의 결과인지 매칭 불가 ② REST 만으로는 **실패를 관측할 방법이 아예 없었다**(WS 구독이 유일 경로 — svc-gateway 커미셔닝 §). 모바일은 WS 레인 없이 동작하므로 실패 판정이 불가능했다.

- **`commission_id`**: Gateway 가 요청 시 UUID 생성 → `CommissionRequest` 로 전달 → `CommissioningResultEvent` 와 WS 메시지에 반향. 202 응답 body 로도 반환한다.
- **상태 키 `omnihub:state:device:commission:{commission_id}`** (TTL 10분, **writer = Matter Service** — 커미셔닝 생명주기 소유자, DM5.2 writer-owns 와 동일 원칙). 값 = `{status: "pending"|"ready"|"failed", node_id?, reason?}`. Gateway 는 **읽기 전용**이며 `GET /api/devices/commission/{id}` 로 노출한다.
- **pending 기록은 ACK 이전**에 수행한다. 202 를 받은 클라이언트가 즉시 폴링해도 404 레이스가 발생하지 않게 하는 순서 불변식이다.
- **단일 in-flight 강제**: 진행 중(`pending`) 커미셔닝이 있으면 신규 요청을 **거부**한다(Gateway `409 Conflict`). 근거 — ⓐ IP 없는 mDNS 폴백 경로는 복수 commissionable 기기 환경에서 대상 오선택 위험이 실재하고 ⓑ 세대 단위 시스템이라 동시 커미셔닝 수요가 없다. `knownAddress` 경로만 병렬 허용하는 선택적 완화안은 복잡도 대비 이득이 없어 기각했다.

> **응답 의미론 불변식:** `202` 는 **작업 접수**이며 성공이 아니다. 최종 판정은 `GET /api/devices/commission/{id}` 의 `status` 또는 WS `commissioning_result` 로만 내린다. 모바일 OS 통지(Android `sendCommissioningComplete()` / iOS extension 정상 반환)는 `status:"ready"` 확인 후에만 호출한다.

### 2. OmniHub 등록 기기를 타 플랫폼으로 전파 (Open Multi-Admin)
- 사용자가 OmniHub UI에서 타 플랫폼 연동용 페어링 창을 요청할 때 가동됩니다.
- Gateway가 **`MatterService.OpenCommissioningWindow(node_id, timeout_seconds=300)`** gRPC를 호출하면, Matter Service는 `matter.js` API를 호출해 해당 기기의 커미셔닝 윈도우를 개방하고 일회용 수동 페어링 코드/QR 문자열을 반환하여 UI에 시각화해 줍니다.

---

## DM2.1 — 가용상태(availability) 정규화·전파 및 LLM 격리 (D23-1 M4)

기기 가용상태는 Matter의 두 신호(컨트롤러 연결상태 / 브리지 reachable)와 브리지 토폴로지·ICD 여부가 결합돼야 결정된다. 이 입력은 **svc-matter만** 관측 가능하므로, svc-matter가 전부를 정규화하여 단일 3-상태 `availability ∈ {online, offline, sleeping}`(노드·ep별)을 산출·전파한다. Agent는 받은 값을 그대로 사용한다.

### 입력 신호 (matter.js)

| 대상 | 신호 | API |
|---|---|---|
| 직접 연결 노드 | 컨트롤러 연결상태 `NodeStates` | `PairedNode.events.stateChanged` — `Connected(0)·Disconnected(1)·Reconnecting(2)·WaitingForDeviceDiscovery(3)` |
| 브리지 하위 기기 | Bridged Device Basic Information `reachable`(필수) | cl 57 attribute + `reachableChanged` 이벤트(`reachableNewValue:boolean`) |
| ICD 여부 | root에 ICD Management(cl 70) 보유 | `node.deviceInformation.isIntermittentlyConnected` |

> 직접 노드의 Basic Information(cl 40) `reachable`은 optional·"implicitly True"라 신뢰 불가 — 직접 노드 가용성은 `NodeStates`가 유일한 진실이다.

### 정규화 규칙

```
직접 노드:
  NodeStates == Connected                          → online
  NodeStates == Reconnecting                       → 직전 availability 유지 (debounce)
  NodeStates == Disconnected/WaitingForDeviceDiscovery
      → isIntermittentlyConnected(ICD)  ? sleeping  : offline

브리지 하위 endpoint:
  availability = (브리지노드 NodeStates == Connected) AND (endpoint cl57 reachable) ? online : offline
  (브리지 하위는 sleeping 없음 — 브리지는 상시전원, ICD 아님)
```

- **브리지 offline 캐스케이드**: 브리지 노드의 `stateChanged`가 끊기면 하위 기기의 `reachableChanged`는 더 이상 도착하지 않는다. 따라서 브리지 노드가 非Connected가 되면 **그 하위 전 endpoint를 즉시 offline으로 캐스케이드**한다. 미적용 시 죽은 브리지 뒤 기기가 `online`으로 영구 고착된다.
- **Reconnecting debounce**: `Reconnecting`(세션 끊김·주소는 앎)은 순간 단절일 수 있어 직전 availability를 유지하고, `WaitingForDeviceDiscovery`(주소 포기·MDNS 대기)에 도달해야 offline/sleeping으로 전환한다. matter.js 자체 상태기계를 debounce로 재사용 — 별도 타이머 불요. **ICD는 예외** — 非Connected면 즉시 sleeping(자는 게 정상).
- **방전 ICD ≡ sleeping**: NodeStates에 sleeping 전용 값이 없어 방전된 ICD와 자는 ICD를 구분할 수 없다. 따라서 방전 ICD는 영구 offline으로 뜨지 않으며, 지속 불가 ICD는 **M3 pending 큐 만료(`EXPIRED`→`queued_result`)**로만 사후에 드러난다(M4+M3 결합).

### 전파 (전용 채널)

```
availability 변화 감지
  ① Redis HSET omnihub:state:device:attr:(node_id):(ep)
       availability → "online" | "offline" | "sleeping"
     (기존 online·sleeping 불리언 2-필드를 단일 availability 3-상태로 통합)

  ② Redis PUBLISH omnihub:event:device:availability
       AvailabilityChangedEvent { ts, node_id, ep, state }
```

- attribute report와 별개 채널(M2/M3와 동일 — 관심사 1개 = 채널 1개). availability는 Matter 클러스터 속성이 아니므로 `attribute_changed`에 의사-속성으로 싣지 않는다(폐기한 cl=0 안 회피).
- HSET→PUBLISH 순서 보장(DM4와 동일). 노드 복귀(online 전환) 시 pending 큐 재전달(DM5.1)이 함께 동작한다.

### Agent 격리 (소비)

- Agent는 `availability` 채널을 구독해 `HomeContext`에 즉시 반영한다.
- **offline**(고장·통신불가) → 기기를 "(오프라인 - 조작 불가)"로 표기, `control_device` 사전 검증에서 원천 차단(gRPC 타임아웃 낭비 없이 즉시 피드백).
- **sleeping**(ICD 절전) → **차단하지 않는다**. 정상 상태이며 제어는 DM5.1 pending 큐로 접수(`queued: true`)된다. HomeContext 라벨 "절전(명령 예약됨)". ⛔ 단 **ICD 신뢰 제어는 현재 미지원**(matter.js check-in 미구현) — LIT-ICD는 wake 미감지로 큐 명령이 TTL 만료될 수 있다(DM5.1 경계 박스).

---

## DM3 — 지원 클러스터 범위

기존의 16개 클러스터에서 스마트 가전, 에너지 제어, 정밀 공기질 케어 및 일회용 게스트 출입 관리를 위해 **총 23개 클러스터**로 범위를 확장하여 지원한다.

> **2026-06-13 D23-1 M1 정정:** 클러스터 ID 8건을 Matter 표준으로 정정 — Occupancy(1030)/Illuminance(1024) 스왑 복원, CO2 1037, PM2.5 1066, PM10 1069, AirQuality 91, PowerSource 47, WindowCovering 258, **IasZone(1280, Zigbee 잔재) 제거 → BooleanState(69)·SmokeCoAlarm(92) 대체**(21→22개). 본 표가 ID 정본이며 db-schema.md §4.4 sensor_view와 정합.

> **2026-06-13 D23-1 M2 추가:** Switch(59) 클러스터 추가(무선 버튼 — 이벤트 전용, 22→23개) + Matter 프로토콜 Event 전량 패스스루 발행 신설(DM4 참조).

| 클러스터 ID | 이름 | 지원 기능 및 OmniHub 연계 시나리오 |
|---|---|---|
| 6 | OnOff | on, off, toggle (기본 스위치 제어) |
| 8 | LevelControl | moveToLevel (0~254) (디밍 및 밝기 조절) |
| 768 | ColorControl | moveToHue, moveToSaturation, moveToColorTemperature |
| 513 | Thermostat | occupiedCoolingSetpoint, occupiedHeatingSetpoint 읽기/쓰기 |
| 514 | FanControl | fanMode 설정 |
| 516 | ThermostatUserInterfaceConfiguration | 잠금 설정 |
| 59 | Switch | InitialPress·MultiPressComplete·LongPress **이벤트** 구독 (무선 버튼/리모컨 트리거 — M2) |
| 1030 | OccupancySensing | occupancy 구독 (실시간 재실 감지) |
| 1026 | TemperatureMeasurement | measuredValue 구독 (실내 온도 감시) |
| 1029 | RelativeHumidityMeasurement | measuredValue 구독 (실내 습도 감시) |
| 1024 | IlluminanceMeasurement | measuredValue 구독 (조도 모니터링) |
| 69 | BooleanState | stateValue 구독 (도어/창문 접점·누수 1차 감지) |
| 92 | SmokeCoAlarm | ExpressedState/SmokeState 구독 (연기·CO 화재 경보) |
| 257 | DoorLock | lockState 구독, LockDoor/UnlockDoor, **게스트 시간한정 임시 출입**(`GrantGuestAccess`/`RevokeGuestAccess` — YearDayScheduleUser, DM5.3 / D23-1 M7) |
| 258 | WindowCovering | currentPositionLiftPercentage, UpOrOpen/DownOrClose |
| 91 | AirQuality | airQuality 구독 (공기질 단순 등급 모니터링) |
| 1037 | CarbonDioxideConcentrationMeasurement | measuredValue 구독 |
| 47 | PowerSource | batPercentRemaining, wiredCurrentType 구독 |
| **144 (0x0090)** | **Electrical Power Measurement** | **Active Power, Voltage, Current 실시간 계측 (스마트 절전 Smart Eco-Saver 연계)** |
| **96 (0x0060)** | **Operational State** | **Counting Down Time, 완성 단계(Complete) 구독 (세막기/건조기 완료 가사 비서 연계)** |
| **129 (0x0081)** | **Valve Configuration & Control** | **Valve Open/Close, AutoCloseTime 설정 (침수 감지 시 메인 급수 차단 연계)** |
| **1066 (0x042a)** | **PM2.5 Concentration Measurement** | **MeasuredValue 실시간 미세먼지 입량 구독 (실내 공기질 집중 케어 모드 연계)** |
| **1069 (0x042d)** | **PM10 Concentration Measurement** | **MeasuredValue 실시간 미세먼지 입량 구독 (실내 공기질 집중 케어 모드 연계)** |

제어/센서 클러스터가 전혀 없는 Root Node(endpoint 0)는 Agent HomeContext 주입 대상에서 영구 필터링한다 (LLM 토큰 절약).

> **명령 필수인자 계약 (호출자 책임).** matter.js는 `moveToLevel`(LevelControl 8)·`moveToColorTemperature`(ColorControl 768) 명령에서 `transitionTime`·`optionsMask`·`optionsOverride`를 **필수 필드로 요구**한다 — 누락 시 `ValidationMandatoryFieldMissingError`가 발생한다. Matter 서비스는 `InvokeCommand` 인자를 그대로 전달하는 **pass-through**라 이 필드를 대신 채워주지 않으므로, **인자 충족은 호출자 책임**이다. Agent는 `_MATTER_CMD_DEFAULTS = {transitionTime:0, optionsMask:0, optionsOverride:0}`로 충족한다(`services/agent/core.py:1226` — `transitionTime=0`(즉시)·`optionsMask=0`·`optionsOverride=0`(옵션 비트 미설정)). Gateway-direct REST로 직접 `InvokeCommand`를 호출하는 경로도 동일하게 세 필드를 채워야 한다.

---

## DM4 — 속성 구독 & 이벤트 발행

기기 속성 변화 콜백 감지 시 다음 두 가지를 원자적으로 실행한다.

```
속성 변화 감지 (matter.js 콜백)
  ① Redis HSET omnihub:state:device:attr:(node_id):(ep)
       [cl:(attribute)] → raw_value
     (공유 캐시 갱신 — 최신 정합 상태 보장)

  ② Redis PUBLISH omnihub:event:device:attribute_changed
       AttributeChangedEvent { ts, node_id, ep, cl, attribute, value }
     (Agent AutomationEngine 트리거)
```

**순서 보장:** HSET 먼저, PUBLISH 이후. Agent가 이벤트 수신 후 `HGETALL`로 캐시를 읽으면 항상 최신 상태를 얻는다.

### Matter 프로토콜 Event 발행 (D23-1 M2)

attribute report와 별개로, matter.js가 보고하는 **Matter Event**(OperationCompletion, LockOperation, DoorLockAlarm, InitialPress 등 일회성 발생)는 전량 패스스루로 발행한다.

```
Matter Event 수신 (matter.js 콜백)
  Redis PUBLISH omnihub:event:device:matter_event
    MatterEventMsg { ts, node_id, ep, cl, event, priority, event_number, payload }
```

- **HSET 없음** — Event는 일회성 발생이지 상태가 아니므로 `state:device:attr` 캐시를 갱신하지 않는다(PUBLISH only). HSET→PUBLISH 불변식은 attribute report에만 적용된다.
- **하드코딩 필터 금지(DM7 철학)** — 클러스터·이벤트명 목록 없이 전량 릴레이. 신규 기기의 신종 이벤트도 코드 수정 없이 흐른다.
- **소비**: Agent가 구독해 `evt:{event_name}` 트리거 평가(db-schema.md §3.1) + DuckDB 적재(`attribute="evt:{event}"`, source='device' — db-schema.md §4.1). `event_number`로 재구독 시 중복 수신을 dedup한다.

---

## DM5 — gRPC 서비스 메서드

주소(TCP): `matter:50053`

전체 proto 정의는 [ipc-contracts.md §4](ipc-contracts.md) 참조.

| 메서드 | 요청 | 응답 | 설명 |
|---|---|---|---|
| `Commission` | `CommissionRequest` | `CommissionResponse` | 신규 기기 페어링 시작 |
| `InvokeCommand` | `InvokeCommandRequest` | `InvokeCommandResponse` | 기기 명령 실행 |
| `WriteAttribute` | `WriteAttributeRequest` | `WriteAttributeResponse` | 기기 속성 직접 쓰기 |
| `GetNodeState` | `GetNodeStateRequest` | `GetNodeStateResponse` | 온디맨드 능동 read(Read Attribute)+캐시 갱신 — 자가치유(선택 `ep` 범위). sleeping ICD는 캐시 last-known 반환 (D23-1 M6: 구 ScanDeviceState 통합) |
| `GetNodes` | `GetNodesRequest` | `GetNodesResponse` | 전체 커미셔닝 노드 목록 |
| `RemoveNode` | `RemoveNodeRequest` | `RemoveNodeResponse` | 기기 삭제 (Decommission) |
| `OpenCommissioningWindow` | `OpenCommissioningWindowRequest` | `OpenCommissioningWindowResponse` | 타 플랫폼 공유용 임시 페어링 코드 발급 |
| `GrantGuestAccess` | `GrantGuestAccessRequest` | `GrantGuestAccessResponse` | DoorLock 게스트 시간한정 PIN 발급 (슬롯 할당+SetUser/SetCredential/SetYearDaySchedule) — D23-1 M7 |
| `RevokeGuestAccess` | `RevokeGuestAccessRequest` | `RevokeGuestAccessResponse` | 게스트 출입 회수 (ClearUser) — D23-1 M7 |

### GetNodeState 자가치유 의미 (D23-1 M6)

`GetNodeState`는 캐시 조회가 아니라 **물리 기기 강제 읽기**다. 호출 시:
- 대상(노드 전체 또는 `ep` 지정)을 matter.js Read Attribute로 능동 조회.
- 결과를 `state:device:attr` 캐시에 **HSET 갱신**하고 응답으로 반환.
- **PUBLISH 없음** — caller가 응답값으로 자기 상태(HomeContext)를 동기 동기화하므로, 단순 리프레시가 불필요한 자동화 트리거를 유발하지 않는다(`attribute_changed` 미발행).
- **sleeping ICD**: 도달 불가하므로 force-read하지 않고 캐시 last-known + `availability="sleeping"`을 반환한다(블로킹 회피).

기동 시 전체 활성 스캔(flow-device-event §4.1)은 별개로 컨트롤러가 직접 수행(catalog 발행)하며, `GetNodeState`는 런타임 온디맨드 단건 치유(§4.2)에 쓰인다.

### 타임아웃 (D8 기준)

| 호출 경로 | 타임아웃 | 초과 시 gRPC Status |
|---|---|---|
| Agent → MatterService.InvokeCommand | **15초** (`COMMAND_TIMEOUT_MS = 15_000`) | `UNAVAILABLE` |
| Agent → MatterService.WriteAttribute | **15초** (`COMMAND_TIMEOUT_MS = 15_000`) | `UNAVAILABLE` |

초과 시 Agent는 LLM에 에러를 반환하고, 사용자에게 "기기 응답 없음"을 안내한다.

### InvokeCommandResponse `queued` 필드

`InvokeCommandResponse`에는 `queued: bool` 필드가 있다. ICD(Intermittently Connected Device — 배터리 슬리핑 기기)에 명령을 내릴 때, 기기가 현재 오프라인(슬리핑) 상태이면 Matter Service는 명령을 fire-and-forget으로 즉시 응답하고 `queued: true`를 반환한다. 상시 연결 장치는 동기 처리 후 `queued: false`를 반환한다. ICD 판별 기준은 `ICD Management` 클러스터(ID `0x0046` = 70, **root endpoint(0)**) 보유 여부다(`isIcdNode`는 matter.js 네이티브 `node.deviceInformation.isIntermittentlyConnected` 사용 — 라이브러리가 root serverList 기준으로 산출. 구 `getDevices()` 순회는 app endpoint만 봐 root 클러스터를 못 보는 버그였음). ⛔ **ICD 신뢰 제어는 현재 미지원** — 큐는 접수되나 LIT-ICD wake 미감지로 만료될 수 있다(DM5.1 경계 박스).

> **`WriteAttributeResponse` `queued` 비대칭 노트.** `InvokeCommandResponse`와 달리 `WriteAttributeResponse`에는 `queued` 필드가 없어, 속성 직접 쓰기 경로는 ICD 큐잉 여부를 응답으로 구분할 수 없다. (write도 FIFO 추적 큐에는 정확 키잉(`n:ep:cl:attr`)으로 적재되지만, 큐잉 결과는 응답 비대칭으로 호출자에 직접 노출되지 않는다.)

### Trace 로깅 아키텍처

gRPC 핸들러의 trace 전파는 **ambient ALS(AsyncLocalStorage) 래핑**으로 처리한다. 서버 등록 시 `wrapHandlersWithTrace`(index.js:258-269,1047)가 각 핸들러를 감싸 `call.metadata`의 trace(`x-request-id`/`x-correlation-id`)를 `runWithTrace`로 ALS 컨텍스트에 확립한 뒤 원 핸들러를 실행한다. 이로써 핸들러 호출 체인 내부의 모든 `log` 호출이 logger mixin을 통해 trace 필드를 **자동 방출**하며, 핸들러마다 수동으로 reqLog를 스레딩할 필요가 없다.

이때 **child 바인딩(`withTrace`)은 사용하지 않는다**(중복 trace 제거 픽스, 커밋 `34d6dfb`). `traceLog(call)`(index.js:250-256)는 child를 바인딩하지 않고 plain `log`를 반환한다 — ambient mixin(동적)과 child(정적)를 병용하면 trace 필드가 이중으로 방출되기 때문이다(라이브 E2E 2026-06-23 관측).

### 로그 레벨·이벤트 태그 정책 (2026-06-25 — ✅ 구현 완료, omnihub 로그 + matter.js 브리지)

> 정본 전역 규약 = `CLAUDE.md` 로깅 규격(`event`/`src` 필드). 본 절은 matter 서비스 적용. 레벨은 `info`/`warn`/`error`(+`debug`) 유지, **NOTICE 미도입** — 마일스톤은 레벨 불변 + `event` 필드, matter.js 라이브러리 로그는 pino로 브리지해 단일 스트림에 합친다. 메시지 식별자 기준(줄번호는 휘발).

**(1) omnihub 자체 로그 — 3분류**

- **debug 강등** (평시 firehose 제거 — 루틴 request/event 트레이스, **14개 ✅**): `matter_event published`(이벤트마다 1회·Redis 스트림이 진실원천; 로그 payload 키 `event`→**`matter_event`**로 리네임해 taxonomy `event`와 충돌 회피) · `gRPC GetNodeState called`(상태 폴링마다) · `gRPC GetNodes called` · `gRPC InvokeCommand` · `gRPC WriteAttribute` · `ICD command queued (pending)` · `ICD WriteAttribute queued (pending)` · `queued_result published` · `node online — delivering pending` · `gRPC Commission requested` · `gRPC OpenCommissioningWindow` · `gRPC GrantGuestAccess` · `gRPC RemoveNode` · `gRPC RevokeGuestAccess`(요청). **불변식: 모든 gRPC 진입 트레이스는 debug, 성공 마일스톤만 info+event**(성공이 마일스톤 운반). ※ `publishAttributeChange`(=`device_state`, 최빈 트래픽)는 **이미 무로그**(실패만 error) — 유지.
- **info 유지** (저빈도 정상): `availability changed`(⚠️플랩 잦으면 debug) · `Redis re-mirror complete (X2)` · `Redis reconnect detected (X2)` · `guest credential swept (expired)`.
- **레벨 불변 + `event` 태그** (마일스톤):

  | 메시지 | 레벨 | `event` |
  |---|---|---|
  | Commissioning succeeded | info | `device.commissioned` |
  | `node removed`(RemoveNode 성공 — 신설 라인) | info | `device.removed` |
  | Commissioning window opened | info | `device.window_opened` |
  | Restored commissioned node | info | `device.restored` |
  | GrantGuestAccess ok | info | `guest.granted` |
  | `guest access revoked`(RevokeGuestAccess 성공 — 신설 라인) | info | `guest.revoked` |
  | Matter Service starting | info | `service.starting` |
  | CommissioningController started | info | `service.controller_ready` |
  | Matter Hub Service running | info | `service.ready` |
  | Manifest registered | info | `service.registered` |
  | service:down 발행·종료 | info | `service.shutdown` |
  | **Commissioning failed** | **error** | `device.commission_failed` |
  | **RemoveNode failed** | **error** | `device.remove_failed` |

  → `error` + `event` 조합(commission/remove 실패)이 "중요한 실패"를 레벨 격하 없이 표식(중요도 ⊥ 심각도).
  나머지 warn/error(실패 경로)는 레벨 적정 — 재분류 없음.

**(2) matter.js 라이브러리 로그 수용 — pino 브리지**

matter 서비스 entry에서 matter.js `Logger.destinations.default`를 교체해 자체 plaintext 싱크 대신 공유 pino로 포워딩한다:
`write(text, message) → log[mapLevel(message.level)](text, { src:'matter.js', facility: message.facility })`.

- **레벨 매핑**: `DEBUG→debug` · `INFO→info` · **`NOTICE→info`**(NOTICE 레벨 없음 — `src:"matter.js"`로 구분) · `WARN→warn` · `ERROR→error` · `FATAL→fatal`.
- **floor (필수)**: matter.js 기본이 `DEBUG` firehose(`@matter` `LogDestination` 기본값)이므로 바닥을 올린다 — `MATTER_LOG_LEVEL`(=matter.js `log.level`) env로 제어(**권장 기본 `info`**, 디버깅 시 `debug`). compose env 한 줄. ⚠️ 단발 대용량: matter.js NOTICE의 `Diagnostics follow`(전체 진단 트리 덤프)는 종료/크래시 시 큰 info 덩어리 → crash-loop(D12)에서 반복 가능, 필요 시 이 facility만 debug 강등 고려.
- **trace 상관**: gRPC ALS 스코프 내(예: Commission 처리 중) matter.js 로그는 mixin이 trace 자동 부착. 자체 async(구독·타이머)는 스코프 밖 → trace 없음(수용 — 분리 스트림보다 우위).

**(3) 통합 질의 (단일 JSON 스트림, 3축)**

```
jq 'select(.event)'                              # 마일스톤 서사(우리 큐레이트만)
jq 'select(.event=="device.commission_failed")'  # 중요 실패(error+event)
jq 'select(.src=="matter.js" and .facility=="InteractionServer")'  # 라이브러리 서브시스템
jq 'select(.trace.request_id=="<id>")'           # 한 커미셔닝의 전 로그(우리+matter.js)
```

**적용 범위**: ✅ **전체 구현 완료(2026-06-25)** — (1) omnihub 로그: debug 강등 14 + `event` 태그 13(성공 마일스톤 2줄 신설 `node removed`·`guest access revoked`), `matter_event` payload 키 리네임. (2) **matter.js→pino 브리지**(`index.js`): `Logger.destinations.default.{format=plain, write→log[mapLevel](text,{src:"matter.js",facility})}` + `Logger.level=MATTER_LOG_LEVEL`(기본 info) + compose `MATTER_LOG_LEVEL` env. 레벨 매핑 `DEBUG→debug·INFO/NOTICE→info·WARN→warn·ERROR→error·FATAL→fatal`. **⚠️ 2중 게이트(AND)**: `MATTER_LOG_LEVEL`=matter.js 발화 게이트(firehose 차단), omnihub `LOG_LEVEL`=pino 출력 게이트 — matter.js debug는 둘 다 debug여야 보임. 검증: `node --check`·런타임 smoke(matter.js `Logger.get().info/notice/error`→pino JSON `src:"matter.js"`·facility, debug 게이트 확인)·`backfill.test.js` 4건. 전역 `event` 규약은 `CLAUDE.md` 정본.

### DM5.1 — ICD pending 큐 (D23-1 M3)

> ⛔ **ICD 신뢰 제어 — 현재 미지원 (2026-06-18 결정).** 본 큐의 **재전달 트리거(wake)는 matter.js `PairedNode.stateChanged → Connected`**(재연결)에 묶여 있다. 그러나 실제 Matter에서 자는 ICD의 wake를 알리는 신호는 **Check-In 메시지(0x50)**이며, **matter.js(현 0.17.3)는 check-in을 client·server 양측 모두 미구현**(`MATTER_COMPATIBILITY.md:16` "ICD is not yet implemented on the client and server side"; `RegisterClient` 자동호출도 없음). 따라서 컨트롤러는 실제 ICD가 깬 순간을 **인지할 수 없고**, `Connected` 전이는 blind mDNS 재시도(15s→…→1h backoff)나 살아있는 구독 리포트 수신에만 의존한다 — **SIT-ICD(idle ≤15s)는 우연히 동작할 수 있으나, LIT-ICD(배터리 도어록 등, idle 분~시간)는 큐 전달이 보장되지 않는다**(대개 TTL 5분 만료).
>
> **방침(전제: matter.js가 ICD를 지원하는 상태에서 운영):** OmniHub는 check-in을 **자체 포크 구현하지 않는다**. 대신 ① 본 M3 구조(isIcdNode 판별·`sleeping`·`queued:true`·pending 큐·wake 콜백)는 **그대로 유지**하여 matter.js upstream이 check-in을 구현하면 **수정 없이 신뢰 동작**하도록 하고, ② 그때까지 **ICD 신뢰 제어는 공식 미지원**으로 둔다. 현재 거동: SIT/reconnect 우연 케이스는 best-effort 동작, LIT 깊은 수면은 **graceful 실패**(`EXPIRED` → `queued_result`)로 통지(무성 손실 아님). `isIcdNode`는 matter.js 네이티브 `node.deviceInformation.isIntermittentlyConnected`(root serverList 기준) 플래그로 정렬되어 **판별 자체는 정확**하다(탐지는 맞고, 막힌 건 하류 wake 가정). 추적: matter.js ICD/check-in 구현 여부. (risks.md)

`queued: true`로 접수된 명령의 보관·재전달·결과 전파 규약.

- **보관**: Matter Service가 노드별 pending 큐에 `{transaction_id, caller, 명령 전문, expires_at}`을 적재한다(`queued: true` 응답과 동시). 인메모리 보관 — 서비스 재시작 시 소실되는 한계는 수용한다(영속화는 비도입).
- **TTL = 5분**: 사용자 의도 신선도 한도. 만료 시 pending에서 제거하고 실패를 발행한다.
- **재전달**: 노드 온라인 전환(wake) 콜백에서 pending 명령을 순차 전달한다. **전달 시점에 caller를 FIFO 추적 큐(flow-device-event.md §3.1)에 재주입**하므로, 이후 도착하는 attributeReport가 `triggered_by`와 결합되어 ICD에서도 user/rule 추적이 성립한다.
- **결과 전파 — 실패만 발행**: 전달 성공은 별도 이벤트 없음(attributeReport가 진실의 원천 루프로 자연 전파). 만료(`EXPIRED`)·전달 오류(`DELIVERY_FAILED`) 시에만 `omnihub:event:device:queued_result`(`QueuedCommandFailedEvent`)를 발행한다. 소비: Agent — caller가 `rule:{id}`면 `execution_history` 보정 행 + 룰 결과 통지(D21-8 notify 재사용), `user`면 `notify:dispatch`(household, normal)로 알린다.

### DM5.2 — RemoveNode(Decommission) 정리 계약 (D23-1 M5)

`RemoveNode` 처리 시 노드 잔재의 정리는 **소유자별 분산**(OmniHub writer-owns 원칙)으로 수행한다. Matter가 자기 키를 먼저 정리하고 `node_removed`를 발행하면, 각 소유자가 수신해 자기 키를 정리한다(최종 일관성).

```
RemoveNode(node_id) gRPC
  ① matter.js decommission 수행 + pending 큐(DM5.1) 폐기
  ② Matter 자기 소유 키 정리 (원자 MULTI/EXEC):
       DEL  omnihub:state:device:attr:(node_id):(ep)   — 노드의 전 endpoint
       SREM omnihub:state:device:attr:index             — 해당 멤버
       HDEL omnihub:state:device:unassigned [node_id]    — 미할당이었으면
  ③ Redis PUBLISH omnihub:event:device:node_removed → NodeRemovedEvent { node_id }
  ④ RemoveNodeResponse { ok } 반환

구독자 정리 (node_removed 수신):
  Gateway: HDEL omnihub:state:device:reg 의 node_id:* 전 필드 (reg는 Gateway 소유)
  Agent:   HomeContext.devices / unassigned_devices 에서 제거
           — DuckDB 이력(device_state_log·execution_history)은 **보존**
             (node_id는 stale 참조로 남김 — 과거 통계·absence lookback 가치 유지)
```

- **소유권 준수**: `reg`는 Gateway 소유 키이므로 Matter가 직접 지우지 않는다. Gateway가 `node_removed`를 구독해 자기 키를 HDEL한다(svc-gateway.md). 따라서 Gateway는 `commissioning_result`에 더해 `node_removed`도 구독한다.
- **순서**: Matter 자기 정리 → PUBLISH. 구독자는 수신 후 정리. 재커미셔닝 시 새 node_id가 부여되어 잔존 DuckDB 행과 충돌하지 않는다.

### DM5.3 — 게스트 시간한정 임시 출입 (D23-1 M7)

DoorLock(257)에 방문 기간 동안만 유효한 게스트 PIN을 발급한다. Matter 네이티브 `YearDayScheduleUser`를 사용해 **락 자체가 시간 윈도우 밖 PIN을 거부**한다. 슬롯 할당·명령 시퀀스의 복잡성은 Matter Service가 캡슐화한다(`GrantGuestAccess` 단일 RPC).

**발급 시퀀스 (`GrantGuestAccess`):**
```
① 슬롯 할당 — 락의 NumberOfTotalUsersSupported 조회 + 기존 사용자 상태로 빈 userIndex/credentialIndex/yearDayIndex 선정
② PIN 생성 — 락의 Min/MaxPINCodeLength 범위 내 난수(crypto). ASCII 숫자열을 credentialData 바이트로
③ SetUser(operationType=Add, userIndex, userName=guest_name, userStatus=OccupiedEnabled,
          userType=YearDayScheduleUser(1), credentialRule=Single)
④ SetCredential(operationType=Add, credential={Pin(1), credentialIndex}, credentialData=PIN,
          userIndex, userStatus=OccupiedEnabled, userType=YearDayScheduleUser)
⑤ SetYearDaySchedule(yearDayIndex, userIndex, localStartTime=start_ts, localEndTime=end_ts)
⑥ 레지스트리 기록 + PIN을 응답으로 반환(평문 미보존)
```

**게스트 레지스트리 (회수·UI·추적):**
- Redis `state:device:guest_credential` Hash `{credential_key → {node_id, ep, user_index, guest_name, end_ts}}` — **PIN 평문 제외**.
- 회수(`RevokeGuestAccess`)·만료 sweep·UI 목록의 단일 출처.

**만료 슬롯 회수 (Matter 자체 sweep):**
- Matter Service가 주기(60s) sweep로 레지스트리에서 `end_ts` 경과 항목을 찾아 `ClearUser(userIndex)` 후 레지스트리 제거.
- 보안은 YearDaySchedule가 이미 enforce(윈도우 밖 거부)하므로 sweep는 **슬롯 위생·best-effort**다. 레지스트리가 Redis에 있어 Matter 재시작에도 회수 책임이 유지된다.

**입장 통지(선택):** 게스트가 PIN으로 열면 `LockOperation` 이벤트(M2 `matter_event`, `userIndex`로 게스트 식별)가 흐르므로, Agent가 household 통지("게스트 출입")로 재사용 가능.

> **Timed Invoke:** Matter 스펙상 DoorLock 보안 명령은 timed interaction이 권장되나 matter.js가 강제 메타데이터를 노출하지 않는다(검증됨). 구현 시 `setUser`/`setCredential` 호출의 timed invoke 요구를 재확인한다.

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
  "availability": "online",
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

Agent는 CatalogEvent를 수신하여 `HomeContext.unassigned_devices`에 추가한다. 사용자가 UI에서 할당을 완료하면 Gateway가 `omnihub:event:home:profile_updated`를 발행하고, Agent가 해당 기기를 `HomeContext.devices`로 이동한다.

---

## 기동 & 서비스 디스커버리

Matter Service는 확장 서비스로서 기동 시 Manifest를 Redis에 등록한다.

```json
{
  "name": "matter",
  "version": "1.0.0",
  "sockets": {
    "grpc": "matter:50053"
  },
  "tools": [],
  "events": [
    "omnihub:event:device:attribute_changed",
    "omnihub:event:device:availability",
    "omnihub:event:device:matter_event",
    "omnihub:event:device:queued_result",
    "omnihub:event:device:catalog",
    "omnihub:event:device:node_removed"
  ],
  "context_contributions": {}
}
```

> **`events[]` 의미 (정본):** `events[]`는 **Agent가 manifest를 통해 동적 구독(SUBSCRIBE)하는 채널 집합**이다(`agent/main.py` — `ext_channels`). 서비스가 발행하는 전체 채널의 광고가 아니다. 따라서 `omnihub:event:device:commissioning_result`는 **events[]에서 제외**한다 — Agent가 구독하지 않고 Gateway만 WS 푸시용으로 하드코딩 구독하기 때문이다(matter는 commissioning_result를 계속 발행한다). 반면 `node_removed`는 Gateway뿐 아니라 Agent도 구독하므로 포함된다.

## gRPC 커넥션 복구 (R24)

Matter Service 크래시 및 재기동 시 gRPC Client(Agent/Gateway) 측에서 Broken Pipe가 발생할 수 있다.

**예방책:** gRPC Client 초기화 시 재연결 백오프 및 자동 복구 정책(`serviceConfig` retry policy)을 채널 매개변수로 주입한다. 서비스 재기동 시 Stub 레벨에서 투명하게 자가 복구한다.

---

## DM7 — 향후 기기 추가에 대응하는 동적 카탈로그 디스커버리 (Dynamic Discovery Strategy)

`matter.js` 생태계의 성장에 따라 향후 Matter 표준에 신규 디바이스 타입(예: 로봇청소기, 충전기 등)이 지속적으로 추가될 때 백엔드/프론트엔드 코드의 대대적인 수정이나 재컴파일 없이 기기를 즉시 지원하기 위해 **동적 메타데이터 주입 패턴 (Metadata-driven Dynamic Integration)**을 준수한다.

### 1. 런타임 기기 기능 탐색 (Dynamic Introspection)
*   Matter Service는 새로운 기기를 페어링하거나 기동할 때, 기기 종류를 하드코딩해서 분류하지 않는다.
*   `matter.js` 런타임 API를 통해 각 Endpoint가 탑재한 **(1) 클러스터 ID 목록, (2) 속성 명세(Attribute Schema), (3) 디바이스 피처 맵(Feature Map)**을 런타임에 동적으로 직접 읽어낸다.
*   이 탐색된 메타데이터를 구조화하여 `CatalogEvent`로 Redis 및 Agent에 고스란히 전파한다.

### 2. 스키마 무관여 상태 캐싱 (Agnostic State Caching)
*   Redis 공유 상태 캐시(`omnihub:state:device:attr:(node_id):(ep)`)에 특정 속성을 하드코딩 분기하지 않고, **`cl:(cluster_id):(attribute)` $\rightarrow$ `value`**로 범용 저장한다. 여기서 `cluster_id`는 숫자, `attribute`는 matter.js가 런타임에 제공하는 속성 **이름**이다(D23-1 M8 — `AttributeChangedEvent.attribute`·redis-keys §2·db-schema sensor_view와 동일 관례). 이름은 하드코딩이 아니라 동적 introspection 결과이므로 DM7 스키마 무관여 원칙과 일치한다.
*   이로써 백엔드는 어떤 외계 클러스터나 속성이 들어와도 데이터베이스 스펙 수정 없이 동일한 해시 구조체로 유연하게 캐싱 및 릴레이할 수 있다.

### 3. 메타데이터 기반 LLM 및 UI 렌더링 (Metadata-driven Prompt & UI)
*   **Agent (LLM 추론)**: Agent는 DB에 정의된 디바이스 타입을 대조하는 것이 아니라, 디바이스가 런타임에 소유한 **클러스터 ID 및 Feature의 활성 유무**를 읽어 들여 "이 기기는 디밍이 가능한 조명이다" 혹은 "에너지 모니터링이 되는 콘센트다"라는 지식을 **HomeContext 메타데이터 해석기**를 통해 온디맨드로 인지하여 LLM 시스템 프롬프트에 주입한다.
*   **Vite Web UI (동적 컴포넌트 조립)**: 프론트엔드 역시 기기별 정적 컴포넌트를 그리지 않고, 해당 기기의 Endpoint가 가진 **클러스터 속성 목록을 매핑**하여 `OnOff`(스위치 버튼), `LevelControl`(밝기 슬라이더), `PowerMeasurement`(에너지 모니터링 그래프) 등의 단위 UI 위젯을 동적으로 조합(Composite Layout)하여 렌더링한다.

이 동적 디스커버리 구조를 확립함으로써, OmniHub는 향후 매터 스펙 고도화 시 **단 한 줄의 코드 수정 없이 신규 가전 및 센서를 즉각 연동하고 실시간 상태를 감시**할 수 있는 강력한 무한 확장성을 획득한다.

---

## 추후 작업 항목 (Backlog)

| 항목 | 설명 | 우선순위 |
|---|---|---|
| CSA DCL 제품 메타데이터 조회 | commissioning 완료 후 `vendorId + productId`로 DCL REST API를 조회해 제품 이미지, 사용 설명서 URL, Matter 인증 상태(Active/Revoked)를 보강. 선택적 enhancement — 미등록 제품이 많으므로 fallback 처리 필요 | 낮음 |

