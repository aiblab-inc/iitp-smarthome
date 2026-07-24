# OmniHub Matter 커미셔닝 — 모바일 개발자 가이드

> **대상:** OmniHub 모바일 앱(iOS / Android)에서 Matter 기기 커미셔닝을 구현하는 개발자
> **목적:** 인증 서버 없이 커미셔닝 API를 실제 기기로 테스트할 수 있는 개발 리그(`matter-dev`)의 사용법과 API 계약
> **작성:** 2026-07-24 · 리그 정의 = `docker-compose.matter-dev.yml` · `deploy/matter-dev/nginx.conf`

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
2. 해당 기기에 **commissioning window**를 열어 **임시 pairing code**를 얻는다
3. 그 pairing code를 `POST /api/devices/commission` 으로 OmniHub Gateway에 넘긴다
4. 서버(matter.js)가 IP로 세컨드 어드민 커미셔닝을 수행해 OmniHub fabric에 합류시킨다

> 서버 측 matter.js는 **IP 전용**입니다 (`MATTER_DISABLE_BLE=true`). BLE와 네트워크 프로비저닝은 **전적으로 앱 책임**입니다.
>
> 설계 근거·상세는 `design/mobile.md §1` 및 `design/svc-matter.md §98` 참조. 이 문서는 그것을 재서술하지 않습니다.

### 1.1 ⚠️ pairing code는 두 종류다 — 절대 혼동 금지

커미셔닝이 **두 번**(플랫폼 fabric + OmniHub fabric) 일어나기 때문에 pairing code도 **두 개**입니다. **우리 서버에 넘기는 것은 기기 라벨의 코드가 아닙니다.**

| | 코드 | 어디서 나오나 | 어디로 가나 | 우리 서버(`/commission`)에 넘기나 |
|---|---|---|---|---|
| **① 기기 라벨 셋업코드** | QR `MT:…` 또는 11자리 수동코드 | 기기 몸체·박스에 인쇄 | **플랫폼 SDK가 소비** → Apple Home / Google Home fabric 합류 (BLE·PASE·네트워크) | ❌ **아니오** |
| **② window 임시 코드** | 플랫폼 SDK가 window 개방 후 반환 (QR 또는 수동코드) | ①이 끝난 뒤 앱이 기기에 **commissioning window**를 열어 획득 | matter.js가 IP로 세컨드 어드민 커미셔닝 | ✅ **이것** |

**왜 라벨 코드(①)를 우리 서버에 직접 넘기면 안 되나:** 플랫폼 SDK가 커미셔닝을 끝내면 기기의 **원래 commissioning window가 닫혀** ①의 PASE 세션이 만료됩니다. 따라서 운영에서는 반드시 앱이 **새 window를 열어 얻은 ②**를 넘겨야 합니다.

> **네이티브 SDK가 ②를 QR로 주는지 수동코드로 주는지**는 플랫폼별로 확정 미검증 항목입니다(`design/mobile.md §47` 구현 시점 리스크). **서버는 두 형식을 모두 수용**하므로(`MT:…` prefix 자동 판별) 앱은 SDK가 반환한 값을 **변환 없이 그대로** 넘기면 됩니다.

> **📌 리그 테스트는 예외:** matter-dev 리그에는 플랫폼 SDK가 없고 matter.js가 유일한 커미셔너입니다. 따라서 리그에서는 **신선한 기기의 라벨 코드(①)를 직접** `/commission`에 넘기는 것이 올바른 테스트 경로입니다(QR·수동 모두 가능). **이 "라벨 코드 직접" 방식은 리그 전용이며, 운영 앱 코드에 그대로 옮기면 안 됩니다.**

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
- **리그에서는 기기 라벨의 셋업코드(①, QR 또는 수동)를 직접** `/commission`에 넘깁니다(§1.1). 신선한(미커미셔닝) 기기여야 라벨 코드의 window가 열려 있습니다
- 운영 앱 경로(§1의 1~2단계 → window 개방 후 ② 획득)와 다른 점에 유의(§1.1)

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

{ "pairing_code": "MT:XXXXXXXXXXXXXXXXXXX" }
```

**`pairing_code` 형식 — 두 가지 모두 수용:**

| 형식 | 예 | 비고 |
|---|---|---|
| QR 코드 | `MT:Y.K9042C00KA0648G00` | `MT:` prefix로 자동 판별 (full discriminator) |
| 수동 페어링 코드 | `3497-011-2332` (11자리, 대시·공백 무관) | 8자리 setup passcode ≠ 페어링 코드 (넣으면 실패) |

> **어떤 코드를 넣나:** §1.1 참조. 운영 앱은 네이티브 SDK가 window에서 반환한 **②**를 그대로 넣습니다(QR·수동 어느 쪽이든). 리그 테스트는 기기 라벨의 **①**을 직접 넣습니다.

**성공 — `202 Accepted`**

```json
{
  "status": "commissioning_started",
  "details": "Commissioning initiated. Results will propagate asynchronously via Redis Pub/Sub events."
}
```

> ⚠️ **202는 "시작됨"이지 "성공"이 아닙니다.** 실제 커미셔닝은 비동기로 진행됩니다. 최종 결과는 §7의 방법으로 확인하세요.

**실패 응답**

| 코드 | 의미 | 대응 |
|---|---|---|
| `400` | `pairing_code` 누락 또는 빈 값 | 요청 본문 확인 |
| `502` | matter 서비스 gRPC 호출 실패 (5초 타임아웃 포함) | matter 컨테이너 상태 확인 |
| `503` | Gateway 기동 시 matter 연결 미초기화 | 리그 재기동 |
| `500` | matter 컨트롤러가 명령 거부 | matter 로그 확인 |

### 6.2 기기 목록 조회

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

### 6.3 기기 배정 (라벨 / 공간)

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

### 6.4 기기 제어 (동작 확인용)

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

### ① REST 폴링 (앱이 사용할 정식 경로)

```bash
curl -s http://<호스트IP>:8080/api/devices | jq '.unassigned'
```

`unassigned` 배열에 새 `node_id`가 나타나면 커미셔닝 성공입니다. 앱에서는 커미셔닝 POST 이후 이 엔드포인트를 폴링하세요(권장 간격 2~3초, 타임아웃 60~90초).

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
[앱]  commissioning window 개방 → 임시 pairing code 획득
        │
        ▼
[앱]  POST /api/devices/commission { pairing_code }
        │   ← 202 Accepted (시작됨)
        ▼
[앱]  GET /api/devices 폴링 (2~3초 간격, 최대 60~90초)
        │   ← unassigned 에 새 node_id 등장 = 성공
        ▼
[앱]  사용자에게 이름·공간 입력 UI 표시
        │
        ▼
[앱]  PUT /api/devices/{node_id}/{ep} { label, space_id }
        │   ← 200 OK
        ▼
[앱]  POST /api/devices/control 로 동작 확인 (선택)
```

---

## 9. 제약 사항 (설계상 의도된 동작)

| 항목 | 내용 |
|---|---|
| **`403`이 정상인 API** | 리그는 `omnihub:resident` 권한만 부여합니다. **기기 삭제**(`DELETE /api/devices/{node_id}`) · 공간 삭제 · 게스트 출입 PIN · deprovision 은 상위 권한(`omnihub:critical`)이 필요해 **차단됩니다.** 버그가 아닙니다 |
| **커미셔닝 상태 초기화** | API로 기기를 지울 수 없으므로 `docker compose -f docker-compose.matter-dev.yml down -v` 로 볼륨을 비우세요 |
| **WebSocket(`/ws`) 미동작** | `/ws`는 연결 후 별도 일회용 토큰 인증이 필요해 이 리그에서는 인증되지 않습니다. **결과 확인은 REST 폴링을 사용하세요** |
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
| **결과 수신** | REST 폴링 | **WebSocket 푸시** (`commissioning_result` 메시지) — 폴링은 폴백 |
| **기기 삭제 등** | `403` | `omnihub:critical` 승급(비밀번호 재확인) 후 가능 |

**앱 구현 권장:**
- HTTP 클라이언트에 **인증 헤더 주입 계층을 처음부터 두고**, 리그에서는 비워두는 방식으로 작성
- 커미셔닝 결과 수신은 **WebSocket을 1차, REST 폴링을 폴백**으로 설계 (리그에서는 폴백 경로만 동작)

---

## 11. 트러블슈팅

| 증상 | 확인 사항 |
|---|---|
| `502` 응답 | `docker compose -f docker-compose.matter-dev.yml ps` 로 matter 컨테이너 상태 확인. 로그에서 gRPC bind 확인 |
| `503` 응답 | Gateway가 matter 연결 없이 기동됨 → 리그 재기동 |
| 202는 받았는데 기기가 안 나타남 | ① matter 로그에서 `device.commission_failed` 확인 ② pairing code 만료(대개 수 분) — window 재개방 후 재시도 ③ 기기와 호스트가 같은 서브넷인지 확인 |
| 기기 발견 자체가 안 됨 | 호스트가 **Linux**인지 확인(§3.1). mDNS(`5353/udp`) 방화벽 확인 |
| 모바일에서 `:8080` 접속 불가 | 호스트 방화벽 `8080/tcp` 허용, 리그 호스트 IP 확인(`localhost` 아님) |
| 제어는 `ok:true`인데 기기가 반응 없음 | `queued: true` 인지 확인 — 슬립 기기(ICD)는 다음 wake 시 반영 |

---

## 12. 참고 문서

| 문서 | 내용 |
|---|---|
| `design/mobile.md §1` | 커미셔닝 역할 분담 모델(A) 확정 근거 · 네이티브 구현 고려사항 |
| `design/svc-matter.md` | Matter 서비스 사양 (클러스터·gRPC·BLE 한계 §83 · 모델 A §98) |
| `design/svc-gateway.md` | Gateway REST API 사양 |
| `design/auth.md` | 인증·인가 (프로덕션 권한 모델) |
| `docker-compose.matter-dev.yml` | 리그 정의 |
| `deploy/matter-dev/nginx.conf` | 신원 주입 설정 |

문의·이슈는 OmniHub 백엔드 담당자에게 전달해 주세요.
