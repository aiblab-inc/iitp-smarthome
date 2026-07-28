# OmniHub Matter 커미셔닝 — 모바일 개발자 가이드

> **대상:** OmniHub 모바일 앱(iOS / Android)에서 Matter 기기 커미셔닝을 구현하는 개발자
> **목적:** 인증 서버 없이 커미셔닝 API를 실제 기기로 테스트할 수 있는 개발 리그(`matter-dev`)의 사용법과 API 계약
> **작성:** 2026-07-24 · **개정: 2026-07-28** · 리그 정의 = `docker-compose.matter-dev.yml` · `deploy/matter-dev/nginx.conf`

> ### 📌 2026-07-28 개정 요약 — 기존 구현이 있다면 반드시 읽어주세요
>
> 안드로이드팀 검토 문서(`MATTER_ON_NETWORK_SERVER_GUIDE.md`)를 반영해 **커미셔닝 API 계약이 확장**됐습니다.
>
> 1. **구 §1.1의 "①/② 두 종류 pairing code" 모델을 폐기했습니다.** 앱이 commissioning window 를 열 필요가 없습니다 — iOS·Android 모두 **플랫폼이 credential 을 직접 앱에 건네줍니다**.
> 2. **Android 는 `pairing_code` 로 보낼 수 없습니다.** Play Services 가 주는 값은 `passcode`(정수)+IP+port 이고 **discriminator 가 없어** 페어링 코드로 조립이 불가능합니다. 전용 필드군이 신설됐습니다(§6.1).
> 3. **`202` 응답에 `commission_id` 가 실립니다.** 신설된 **`GET /api/devices/commission/{commission_id}`** 로 최종 성공/실패를 판정하세요(§6.2). 이전까지 REST 만으로는 **실패를 관측할 방법이 없었습니다.**
> 4. **동시 커미셔닝은 `409`** 로 거절됩니다(한 번에 하나).
>
> **iOS `{pairing_code}` 경로는 변경 없습니다** — 기존 구현 그대로 동작합니다.

---

## 1. 먼저 알아야 할 것 — 커미셔닝 역할 분담

OmniHub의 커미셔닝은 **앱과 서버가 나눠서** 수행합니다. 앱이 Matter fabric 자격증명을 직접 발급하지 않습니다.

| 단계 | 수행 주체 |
|---|---|
| 기기 발견 (BLE 스캔) | **모바일 앱** — 플랫폼 커미셔너 |
| PASE (setup code 기반 세션) | **모바일 앱** — 플랫폼 커미셔너 |
| Wi-Fi / Thread 네트워크 프로비저닝 | **모바일 앱** — 플랫폼 커미셔너 |
| 플랫폼 fabric OpCred 발급 | **모바일 앱** — Apple Home / Google Home fabric |
| **OmniHub fabric OpCred 발급** | **서버 (matter.js)** — IP 경유 세컨드 어드민 |

**앱이 해야 할 일 (요약):**

1. 플랫폼 SDK로 커미셔닝을 수행해 기기를 네트워크에 올린다
   - iOS = `MatterSupport` (`MatterAddDeviceRequest` + `MatterAddDeviceExtension`)
   - Android = Home Mobile SDK (`CommissioningClient` + `CommissioningService`)
2. **플랫폼이 콜백으로 건네준 credential**을 받는다 (§1.1 — 앱이 window 를 열 필요 **없음**)
3. 그 credential을 `POST /api/devices/commission` 으로 OmniHub Gateway에 넘긴다 → `202 {commission_id}`
4. 서버(matter.js)가 IP로 세컨드 어드민 커미셔닝을 수행해 OmniHub fabric에 합류시킨다
5. **`GET /api/devices/commission/{commission_id}` 를 폴링**해 최종 성공/실패를 판정하고, 그 뒤에 OS 에 통지한다

> 서버 측 matter.js는 **IP 전용**입니다 (`MATTER_DISABLE_BLE=true`). BLE와 네트워크 프로비저닝은 **전적으로 앱 책임**입니다.
>
> 설계 근거·상세는 `design/mobile.md §1` 및 `design/svc-matter.md DM2 §1` 참조. 이 문서는 그것을 재서술하지 않습니다.

### 1.1 ⚠️ 플랫폼마다 credential의 *종류*가 다르다

> **이 절은 2026-07-28 전면 개정됐습니다.** 구 버전은 *"앱이 commissioning window 를 열어 임시 pairing code(②)를 얻어 넘긴다"* 고 기술했으나 **사실과 다릅니다.** iOS MatterSupport 와 Android Play Services 는 모두 **3P 에코시스템 위임**을 위해 설계돼 있어, 플랫폼이 credential 을 앱에 직접 건네줍니다. 앱이 window 를 열 필요가 없습니다.

| | 앱이 OS에서 받는 값 | 서버로 보내는 형태 |
|---|---|---|
| **iOS** (`MatterSupport`) | `commissionDevice(in:onboardingPayload:commissioningID:)` 의 **`onboardingPayload`** — 기기 원본 setup payload 문자열 | `{"pairing_code": "<payload 그대로>"}` |
| **Android** (Play Services `CommissioningService`) | `onCommissioningRequested(metadata)` — **`passcode`**(long) · **`networkLocation.{ipAddress, port}`** · `deviceDescriptor.{vendorId, productId}` | `{"passcode":N, "ip":"…", "port":N, "vendor_id":N, "product_id":N}` |

**Android 를 `pairing_code` 로 보낼 수 없는 이유:** 매뉴얼 페어링 코드는 `discriminator + passcode + Verhoeff 체크디짓`(21자리면 VID/PID 추가)의 합성물인데, `CommissioningRequestMetadata` 에는 **discriminator 가 없습니다.** passcode 만으로는 코드를 조립할 수 없습니다. 서버도 8자리 정수를 페어링 코드로 해석하지 않습니다(디코더가 11/21자리만 허용 → `Invalid pairing code`).

**Android 는 discriminator 가 필요 없습니다.** Google 공식 샘플앱도 `awaitEstablishPaseConnection(deviceId, ip, port, passcode)` 로 **IP+port 에 직접 PASE** 를 맺습니다. 서버(matter.js)도 동일하게 `knownAddress` 로 직행합니다.

> **Android: IP 필터링은 앱 책임입니다.**
> - IPv6 zone suffix(`%5`, `%30`)는 **반드시 제거**하세요. 그 값은 *휴대폰 내부의* interface index 라 다른 호스트인 서버에서 의미가 없습니다. 서버는 `%` 가 포함된 IP 를 `400` 으로 거절합니다.
> - **link-local(`fe80::/10`, `169.254.0.0/16`)은 보내지 마세요.** 서버에서 라우팅할 수 없습니다. `400` 으로 거절됩니다.
> - IPv4·IPv6 ULA/GUA 처럼 서버가 도달 가능한 주소만 보냅니다.
> - **쓸 수 있는 IP 가 없으면 `ip`·`port` 를 통째로 생략**하세요(`passcode` 만). 서버가 mDNS 로 발견합니다. 다만 이 경로는 복수 기기가 동시에 commissionable 일 때 대상이 모호하니, `vendor_id`/`product_id` 를 함께 보내면 후보를 좁힐 수 있습니다.
> - `port` 는 **가능하면 반드시 보내주세요.** 서버가 주소로 직행하려면 `ip` 와 `port` 가 **둘 다** 필요합니다(하나만 보내면 `400`). 하나라도 없으면 mDNS 폴백으로 떨어집니다.

> **📌 리그 테스트는 예외:** matter-dev 리그에는 플랫폼 SDK가 없고 matter.js가 유일한 커미셔너입니다. 따라서 리그에서는 **신선한 기기의 라벨 셋업코드(QR `MT:…` 또는 11자리 수동코드)를 `pairing_code` 로 직접** 넘기는 것이 올바른 테스트 경로입니다. 라벨 코드는 미커미셔닝 기기에서만 window 가 열려 있습니다. **이 경로는 iOS 운영 경로와 같은 필드**를 쓰므로, Android 필드군은 실단말로만 검증할 수 있습니다.

---

## 2. 테스트 리그 구성

```
  모바일 앱  ──HTTP:8080──▶  nginx  ──▶  gateway  ──gRPC:50053──▶  matter (host-net)
                          (Tyk 대체)      (REST API)                      │
                       고정 신원 헤더 주입                                 ▼
                                            redis  ◀──이벤트──   실제 Matter 기기 (LAN)
```

- **nginx** — 운영의 Tyk(인증 게이트웨이)를 대체. 모든 요청에 고정 신원 헤더를 주입해 **인증 없이** Gateway를 통과시킴. 유일한 외부 노출 지점(`:8080`)
- **gateway** — REST API 서버
- **matter** — `network_mode: host`. 실 LAN의 mDNS / IPv6 link-local로 **실제 기기**와 통신
- **redis** — 커미셔닝 결과 등 비동기 이벤트 전파

auth-server · agent · supervisor는 **기동하지 않습니다**(커미셔닝 경로에 불필요).

---

## 3. 사전 준비

### ⚠️ 3.1 Linux 호스트 필수

`matter` 서비스는 `network_mode: host`로 동작합니다. 실 기기 커미셔닝에는 호스트의 실제 LAN mDNS·IPv6 link-local 접근이 필요합니다.

| 호스트 OS | 실 기기 커미셔닝 |
|---|---|
| **Linux** | ✅ 가능 |
| macOS (Docker Desktop / OrbStack) | ❌ **불가** — host-net이 호스트 WiFi가 아닌 Linux VM에만 연결됨 |
| Windows (WSL2) | ❌ 불가 (동일 사유) |

macOS 개발 환경이라면 **Linux 머신(또는 Linux 서버/미니PC)에 리그를 띄우고**, 모바일 단말에서 그 호스트 IP로 접속하세요.

### 3.2 네트워크

- 모바일 단말 · 리그 호스트 · Matter 기기가 **모두 같은 LAN(같은 서브넷)** 에 있어야 합니다
- 호스트 방화벽에서 `8080/tcp` 및 mDNS(`5353/udp`) 허용

### 3.3 대상 기기

- **BLE 온보딩은 이 리그로 불가** (`MATTER_DISABLE_BLE=true`)
- 기기가 **이미 네트워크(Wi-Fi/Thread)에 올라와 있어야** 합니다 — matter.js가 IP로만 접근하므로
- **리그에서는 기기 라벨의 셋업코드(QR 또는 수동)를 `pairing_code` 로 직접** `/commission`에 넘깁니다(§1.1). 신선한(미커미셔닝) 기기여야 라벨 코드의 window가 열려 있습니다
- 리그는 플랫폼 SDK 를 거치지 않으므로 **Android 필드군(`passcode`+`ip`+`port`)은 리그로 검증할 수 없습니다** — 실단말 + Play Services 경로에서만 확인 가능

---

## 4. 리그 기동

리그 호스트(Linux)에서:

```bash
git clone <repo> && cd nextomnihome
docker compose -f docker-compose.matter-dev.yml up --build
```

기동 확인:

```bash
curl -i http://localhost:8080/health
docker compose -f docker-compose.matter-dev.yml ps
docker compose -f docker-compose.matter-dev.yml logs -f matter    # gRPC 0.0.0.0:50053 bind 확인
```

중지 / 초기화:

```bash
docker compose -f docker-compose.matter-dev.yml down       # 중지 (커미셔닝된 기기 유지)
docker compose -f docker-compose.matter-dev.yml down -v    # 초기화 (커미셔닝 상태 전체 삭제)
```

---

## 5. 인증 — 이 리그에서는 불필요

nginx가 모든 요청에 고정 신원을 주입하므로 **앱은 토큰 없이 그냥 호출**하면 됩니다.

주입되는 신원:

| 헤더 | 값 |
|---|---|
| `X-User-Id` | `dev-mobile-tester` |
| `X-User-Email` | `mobile-dev@omnihub.local` |
| `X-User-Name` | `Mobile Dev Tester` |
| `X-User-Scopes` | `omnihub:resident` |

클라이언트가 보낸 `X-User-Role` · `X-Client-Id` · `X-User-Groups`는 **제거**됩니다(스푸핑 차단).

> **🔒 보안 경고**
> 이 리그의 Gateway는 신원 헤더를 **검증 없이 신뢰**합니다. 폐쇄된 개발 LAN 전용이며 **공개 인터넷에 절대 노출하지 마십시오.**
> **프로덕션에서는 인증이 필수입니다** — §10 참조.

---

## 6. API 레퍼런스

Base URL: `http://<리그호스트IP>:8080`

### 6.1 커미셔닝 시작

```
POST /api/devices/commission
Content-Type: application/json
```

**body 는 credential 2종 중 정확히 하나** — 서버는 **필드 존재**로 분기합니다(문자열 모양 추측 아님).

**iOS — onboarding payload**

```json
{ "pairing_code": "MT:Y.K9042C00KA0648G00" }
```

| 형식 | 예 | 비고 |
|---|---|---|
| QR 코드 | `MT:Y.K9042C00KA0648G00` | `MT:` prefix로 자동 판별 (full discriminator) |
| 수동 페어링 코드 | `3497-011-2332` (11 또는 21자리, 대시·공백 무관) | **8자리 setup passcode ≠ 페어링 코드** — 넣으면 실패 |

MatterSupport 가 준 `onboardingPayload` 를 **변환 없이 그대로** 넣으세요.

**Android — passcode + 주소**

```json
{
  "passcode": 20202021,
  "ip": "fd12:3456:789a::abcd",
  "port": 5540,
  "vendor_id": 65521,
  "product_id": 32769
}
```

| 필드 | 필수 | 출처 | 비고 |
|---|:---:|---|---|
| `passcode` | ✅ | `metadata.passcode` | 1 ~ 99,999,998 |
| `ip` | 조건부 | `metadata.networkLocation.ipAddress.hostAddress` | zone suffix 제거·link-local 제외(§1.1). 없으면 `port` 와 함께 **생략** |
| `port` | 조건부 | `metadata.networkLocation.port` | `ip` 와 **쌍으로** 보내야 함. 있으면 서버가 주소로 직행(가장 빠르고 정확) |
| `vendor_id` | ⭕ | `metadata.deviceDescriptor.vendorId` | mDNS 폴백 시 후보 축소 |
| `product_id` | ⭕ | `metadata.deviceDescriptor.productId` | 〃 |

> 두 그룹을 **동시에** 보내거나 **둘 다** 없으면 `400` 입니다.

**성공 — `202 Accepted`**

```json
{
  "commission_id": "3f2a1c8e-...",
  "status": "commissioning_started",
  "details": "Commissioning initiated. Poll GET /api/devices/commission/{commission_id} or await the commissioning_result WS event for the final outcome."
}
```

> ## ⚠️ 202는 "접수됨"이지 "성공"이 아닙니다
>
> **2xx 를 받았다고 OS 에 성공을 통지하면 안 됩니다.** 실제 커미셔닝은 이 응답 이후 최대 60초 동안 비동기로 진행되며, 여기서 실패할 수 있습니다.
>
> - Android `sendCommissioningComplete()` / iOS extension 정상 반환 → **`status: "ready"` 확인 후에만**
> - Android `sendCommissioningError()` / iOS extension `throw` → `status: "failed"` 이거나 폴링 타임아웃일 때
>
> 응답의 `commission_id` 를 보관했다가 §6.2 로 판정하세요.

**실패 응답** — 오류도 항상 JSON 입니다.

```json
{ "success": false, "error": { "code": "invalid_ip", "message": "link-local addresses (fe80::/10) are not reachable from the Matter controller; omit ip instead." } }
```

| 코드 | `error.code` | 의미 | 대응 |
|---|---|---|---|
| `400` | `missing_credential` | credential 이 하나도 없음 | body 확인 |
| `400` | `ambiguous_credential` | `pairing_code` 와 `passcode` 를 동시에 보냄 | 하나만 |
| `400` | `invalid_passcode` | passcode 범위 밖 (1 ~ 99,999,998) | 값 확인 |
| `400` | `invalid_ip` | IP 문법 오류 · zone suffix(`%`) 포함 · link-local | §1.1 필터링 규칙 적용 |
| `400` | `invalid_address` | `ip`·`port` 중 하나만 보냄 | 둘 다 보내거나 둘 다 생략 |
| `403` | — | `omnihub:resident` 권한 없음 (리그에선 발생 안 함) | 토큰 확인 |
| **`409`** | `commissioning_in_progress` | **다른 커미셔닝이 진행 중** (한 번에 하나) | 3초 간격 재시도(최대 90초) |
| `500` | `matter_rejected` | matter 컨트롤러가 명령 거부 | matter 로그 확인 |
| `502` | `matter_call_failed` | matter gRPC 호출 실패 (5초 타임아웃 포함) | matter 컨테이너 상태 확인 |
| `503` | `matter_unavailable` | Gateway 기동 시 matter 연결 미초기화 | 리그 재기동 |

### 6.2 커미셔닝 상태 조회 ★ 최종 판정 경로

```
GET /api/devices/commission/{commission_id}
```

**`200 OK`**

```json
{ "commission_id": "3f2a1c8e-...", "status": "pending", "success": false }
```
```json
{ "commission_id": "3f2a1c8e-...", "status": "ready", "success": true, "node_id": "node-1234" }
```
```json
{ "commission_id": "3f2a1c8e-...", "status": "failed", "success": false,
  "error": { "code": "commissioning_failed", "message": "TIMEOUT" } }
```

| `status` | 의미 | 앱 동작 |
|---|---|---|
| `pending` | 진행 중 | 계속 폴링 |
| `ready` | Fabric 추가 + 초기 interview + 구독 준비까지 완료 | OS 에 **성공** 통지 |
| `failed` | 실패 (`error.message` 에 사유 — 예 `TIMEOUT`) | OS 에 **실패** 통지 |

**`404`** — 미지의 `commission_id` 이거나 **TTL(10분) 만료**. 둘을 구분하지 않습니다.

> **권장 폴링**: 2~3초 간격, 상한 90초. 서버 내부 커미셔닝 타임아웃이 60초이므로 그 안에 `ready`/`failed` 가 확정됩니다. Play Services 의 커미셔닝 예산(약 2분) 안에 들어옵니다.

### 6.3 기기 목록 조회

```
GET /api/devices
```

**`200 OK`** (ETag 지원 — `If-None-Match` 전송 시 변경 없으면 `304`)

```json
{
  "assigned": [
    { "node_id": "...", "ep": 1, "label": "거실 조명", "space_id": "living-room", "...": "..." }
  ],
  "unassigned": [
    { "node_id": "...", "metadata": { "...": "..." } }
  ]
}
```

- **`unassigned`** — 커미셔닝은 됐지만 아직 이름·공간이 지정되지 않은 기기. **커미셔닝 직후 여기에 나타납니다.**
- **`assigned`** — 라벨·공간이 배정되어 정식 등록된 기기

> 이 응답은 60초 캐시되지만, **커미셔닝 성공 시 캐시가 즉시 무효화**되므로 폴링으로 신규 기기를 지연 없이 감지할 수 있습니다.

### 6.4 기기 배정 (라벨 / 공간)

커미셔닝 후 `unassigned` → `assigned`로 옮기는 단계입니다.

```
PUT /api/devices/{node_id}/{ep}
Content-Type: application/json

{ "label": "거실 조명", "space_id": "living-room" }
```

- `label` · `space_id` 는 **부분 갱신**입니다 — 보낸 필드만 변경되고 누락 필드는 기존 값 유지
- `label` 만 → 이름만 변경 / `space_id` 만 → 공간 이동 / 둘 다 → 온보딩
- `label` 은 빈 문자열 불가. `space_id: ""` 는 "공간 미지정"의 의도적 표현
- 사용 가능한 `space_id` 목록은 `GET /api/spaces`

**`200 OK`** — `{"status":"device assigned successfully"}`

### 6.5 기기 제어 (동작 확인용)

커미셔닝된 기기가 실제로 반응하는지 확인할 때 사용합니다.

```
POST /api/devices/control
Content-Type: application/json

{
  "node_id": "...",
  "ep": 1,
  "cl": 6,
  "command": "on",
  "value": {},
  "transaction_id": "optional-client-id"
}
```

**`200 OK`** — `{"ok": true, "error": "", "queued": false}`

- `queued: true` — 기기가 슬립 상태(ICD)라 명령이 큐에 적재됨. 즉시 반영되지 않음

---

## 7. 커미셔닝 결과 검증 — 3가지 방법

### ① `commission_id` 폴링 (앱이 사용할 정식 경로)

```bash
curl -s http://<호스트IP>:8080/api/devices/commission/<commission_id> | jq
```

`status` 가 `ready`(성공) 또는 `failed`(실패, `error.message` 에 사유)로 확정될 때까지 2~3초 간격으로 폴링합니다(§6.2).

> **왜 이 방법인가:** 구 가이드는 `GET /api/devices` 의 `unassigned` 를 폴링하라고 안내했지만, 그 방법은 **성공만 감지하고 실패는 타임아웃으로 추정**할 수밖에 없었습니다(실패 사유를 얻을 방법이 REST 에 없었음). 또 여러 커미셔닝이 겹치면 **어느 요청의 결과인지 구분할 수 없었습니다.** `commission_id` 경로는 두 문제를 모두 해소합니다.
>
> `GET /api/devices` 폴링은 여전히 유효하며, 커미셔닝 성공 **이후** 배정할 `node_id`·`ep` 를 얻는 데 씁니다(§6.3). 다만 `status:"ready"` 응답의 `node_id` 로 곧바로 특정할 수 있습니다.

### ② 구조화 로그 (가장 명확한 성공/실패 신호)

리그 호스트에서:

```bash
docker compose -f docker-compose.matter-dev.yml logs -f matter \
  | grep -E 'device\.commissioned|device\.commission_failed'
```

성공: `{"event":"device.commissioned","nodeId":"...","msg":"Commissioning succeeded"}`

> 로그는 `msg` 문자열이 아니라 **`event` 필드**로 판별하세요. `msg` 문구는 변경될 수 있습니다.

### ③ Redis 이벤트 구독 (실시간, 디버깅용)

```bash
docker compose -f docker-compose.matter-dev.yml exec omnihub-redis \
  redis-cli psubscribe 'omnihub:event:device:*'
```

주요 채널:

| 채널 | 내용 |
|---|---|
| `omnihub:event:device:commissioning_result` | 커미셔닝 성공/실패 최종 결과 |
| `omnihub:event:device:catalog` | 기기 카탈로그 갱신 |
| `omnihub:event:device:attribute_changed` | 속성 변경 (제어 반영 확인용) |
| `omnihub:event:device:availability` | 온·오프라인 전이 |

---

## 8. 전형적인 앱 구현 플로우

```
[앱]  플랫폼 SDK 커미셔닝 (BLE → PASE → 네트워크 프로비저닝)
        │
        ▼
[OS]  credential 을 앱에 전달  ← 앱이 window 를 여는 게 아님(§1.1)
        │   iOS     : onboardingPayload 문자열
        │   Android : passcode + ip + port (+ vid/pid)
        ▼
[앱]  POST /api/devices/commission { credential }
        │   ← 202 { commission_id }          ★ 성공 아님, 접수됨
        │   ← 409 면 3초 후 재시도 (다른 커미셔닝 진행 중)
        ▼
[앱]  GET /api/devices/commission/{commission_id} 폴링 (2~3초, 상한 90초)
        │   ← status: "pending" → 계속
        │   ← status: "failed"  → sendCommissioningError() / throw   ✗
        ▼
        ← status: "ready" + node_id                                  ✓
        │
        ▼
[앱]  sendCommissioningComplete() / extension 정상 반환   ← 여기서 OS 통지
        │
        ▼
[앱]  GET /api/devices 로 해당 node_id 의 ep 목록 확인
        │
        ▼
[앱]  사용자에게 이름·공간 입력 UI 표시
        │
        ▼
[앱]  PUT /api/devices/{node_id}/{ep} { label, space_id }
        │   ← 200 OK
        ▼
[앱]  POST /api/devices/control 로 동작 확인 (선택)
```

> **동시 커미셔닝은 허용하지 않습니다.** 서버는 한 번에 하나만 처리하고 나머지는 `409` 로 거절합니다(IP 없는 mDNS 경로에서 대상 오선택 위험 + 세대 단위 시스템이라 동시 수요 없음). 여러 기기를 등록할 때는 **한 대씩 끝내고 다음**으로 넘어가세요.

---

## 9. 제약 사항 (설계상 의도된 동작)

| 항목 | 내용 |
|---|---|
| **`403`이 정상인 API** | 리그는 `omnihub:resident` 권한만 부여합니다. **기기 삭제**(`DELETE /api/devices/{node_id}`) · 공간 삭제 · 게스트 출입 PIN · deprovision 은 상위 권한(`omnihub:critical`)이 필요해 **차단됩니다.** 버그가 아닙니다 |
| **커미셔닝 상태 초기화** | API로 기기를 지울 수 없으므로 `docker compose -f docker-compose.matter-dev.yml down -v` 로 볼륨을 비우세요 |
| **WebSocket(`/ws`) 미동작** | `/ws`는 연결 후 별도 일회용 토큰 인증이 필요해 이 리그에서는 인증되지 않습니다. **결과 확인은 `commission_id` 폴링(§6.2)을 사용하세요** — 이제 REST 만으로 실패까지 관측되므로 리그에서도 전 경로 검증이 가능합니다 |
| **동시 커미셔닝 불가** | 한 번에 하나만 처리하고 나머지는 `409`. 여러 대는 한 대씩 순차 등록하세요(§8) |
| **Android 필드군 리그 검증 불가** | 리그에는 Play Services 가 없어 `passcode`+`ip`+`port` 경로는 실단말에서만 확인됩니다. 리그 테스트는 `pairing_code`(iOS 와 동일 필드)로 수행합니다(§1.1) |
| **BLE 온보딩 불가** | 서버 matter.js는 IP 전용입니다. BLE는 앱(플랫폼 SDK) 책임입니다 |
| **agent / chat 미동작** | agent · supervisor 컨테이너가 없습니다. 채팅·자동화 API는 이 리그 범위 밖입니다 |

---

## 10. ⚠️ 프로덕션과의 차이 — 앱 설계 시 반드시 반영

이 리그는 **인증을 우회**합니다. 실제 환경에서는 다음이 달라지므로, 앱 코드를 리그 전제로 작성하지 마십시오.

| 항목 | 개발 리그 | 프로덕션 |
|---|---|---|
| **인증** | 없음 (nginx가 신원 주입) | **필수** — 로그인 후 `Authorization: Bearer <access_token>` |
| **게이트웨이** | nginx | Tyk (JWT 검증 후 `X-User-*` 재주입) |
| **커미셔닝 권한** | 자동 부여 | `omnihub:resident` — 로그인 사용자에 기본 부여되므로 **별도 권한 승급 불요** |
| **결과 수신** | `commission_id` 폴링 | **동일** — 모바일은 폴링이 정본. WS `commissioning_result` 는 웹·월패드용(모바일은 선택) |
| **기기 삭제 등** | `403` | `omnihub:critical` 승급(비밀번호 재확인) 후 가능 |

**앱 구현 권장:**
- HTTP 클라이언트에 **인증 헤더 주입 계층을 처음부터 두고**, 리그에서는 비워두는 방식으로 작성
- 커미셔닝 결과 수신은 **`GET /api/devices/commission/{id}` 폴링**으로 설계 — 리그·프로덕션이 동일하므로 리그에서 검증한 코드가 그대로 갑니다. (WS 를 붙이는 경우 `commissioning_result` 메시지에도 `commission_id` 가 실려 있어 같은 키로 상관할 수 있습니다.)

---

## 11. 트러블슈팅

| 증상 | 확인 사항 |
|---|---|
| `502` 응답 | `docker compose -f docker-compose.matter-dev.yml ps` 로 matter 컨테이너 상태 확인. 로그에서 gRPC bind 확인 |
| `503` 응답 | Gateway가 matter 연결 없이 기동됨 → 리그 재기동 |
| **`409` 응답** | 다른 커미셔닝이 진행 중입니다(한 번에 하나). 3초 간격 재시도. 앞 시도가 실패해 매달려 있다면 최대 90초 뒤 자동 해제됩니다 |
| **`400 invalid_ip`** | zone suffix(`%30`) 를 제거했는지, link-local(`fe80::`)을 걸렀는지 확인(§1.1). 쓸 IP 가 없으면 `ip`·`port` 를 **생략**하세요 |
| **`400 invalid_address`** | `ip` 와 `port` 는 **쌍**입니다. 하나만 보낼 수 없습니다 |
| **`400 ambiguous_credential`** | `pairing_code` 와 `passcode` 를 동시에 보냈습니다. 플랫폼에 맞는 하나만 |
| 202는 받았는데 `status` 가 계속 `pending` | 최대 60초까지 정상입니다. 그 뒤에도 `pending` 이면 matter 컨테이너 로그 확인 |
| `status: "failed"` | `error.message` 확인. `TIMEOUT` = 기기 미발견/미응답 → ① 기기와 호스트가 같은 서브넷인지 ② 페어링 코드·passcode 유효 window 가 열려 있는지 ③ (Android) 보낸 IP 가 서버에서 도달 가능한지 |
| `404` (상태 조회) | `commission_id` 오타이거나 TTL 10분 경과. 커미셔닝을 다시 시작하세요 |
| 기기 발견 자체가 안 됨 | 호스트가 **Linux**인지 확인(§3.1). mDNS(`5353/udp`) 방화벽 확인 |
| 모바일에서 `:8080` 접속 불가 | 호스트 방화벽 `8080/tcp` 허용, 리그 호스트 IP 확인(`localhost` 아님) |
| 제어는 `ok:true`인데 기기가 반응 없음 | `queued: true` 인지 확인 — 슬립 기기(ICD)는 다음 wake 시 반영 |

---

## 12. 참고 문서

| 문서 | 내용 |
|---|---|
| `design/mobile.md §1` | 커미셔닝 역할 분담 모델(A) 확정 근거 · 플랫폼별 네이티브 구현 고려사항 |
| **`design/svc-matter.md` DM2 §1·§1-1** | **커미셔닝 계약 정본** — 플랫폼 credential 2종·`commission_id`·단일 in-flight |
| `design/svc-matter.md` | Matter 서비스 사양 (클러스터·gRPC·BLE 한계 §83) |
| `design/svc-gateway.md` | Gateway REST API 사양 (라우트표·커미셔닝 흐름) |
| `design/auth.md` | 인증·인가 (프로덕션 권한 모델) |
| `docker-compose.matter-dev.yml` | 리그 정의 |
| `deploy/matter-dev/nginx.conf` | 신원 주입 설정 |

문의·이슈는 OmniHub 백엔드 담당자에게 전달해 주세요.
