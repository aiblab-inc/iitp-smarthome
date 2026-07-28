# 모바일 앱 — 고려사항 정리 (Capacitor 네이티브)

> **이 문서의 성격 (정본 경계):** OmniHub 개인 모바일 앱(3종 #3, Capacitor 네이티브 래핑)이 **네이티브 레이어에서 짊어지는 고려사항**을 한곳에 모은 *구현 고려·결정 지원 레이어*다. 메커니즘·라우트·인가 등 **확정 스펙은 여기서 재서술하지 않는다** — 정본은 각 항목에 명시한 문서(`svc-matter.md`·`svc-gateway.md`·`frontend.md §12`·`auth.md`·`presence.md`)이며, 본 문서는 그것을 **참조**한다(D2 "같은 데이터를 두 곳에서 관리하지 않는다"). 작성: 2026-06-30.
>
> **모바일 앱의 본질:** `frontend/mobile`(Vite+React+`@omnihub/ui`) **웹 자산을 Capacitor로 네이티브 래핑**한 단일 산출물이다. UI·chat·제어는 웹 코드가, **BLE/Matter 커미셔닝·presence wake·BSSID 읽기**는 네이티브 플러그인이 담당한다(생체/Passkey 미사용 — critical=비밀번호 `frontend.md §12-1`, 2026-06-30). 따라서 본 문서의 세 주제는 모두 **"웹 ↔ 네이티브 브리지" 위에서 성립**한다.

---

## 1. Matter 커미셔닝 (BLE · PASE · Operational Credential Provisioning)

### 1.1 확정 모델 = A (플랫폼 커미셔너 + matter.js 세컨드 어드민)

정본: **`svc-matter.md §98`(2026-06-18 확정)** · `svc-matter.md §83`(BLE 한계) · `frontend.md §12`.

커미셔닝 3단계(**BLE 전송 → PASE → Operational Credential Provisioning**)를 **누가 수행하는가**가 핵심이다. 확정 모델 A에서 그 책임은 **둘로 쪼개진다**:

| 단계 | 수행 주체 | 비고 |
|---|---|---|
| 기기 발견(BLE 스캔) | **플랫폼 커미셔너** (iOS MatterSupport / Android Home Mobile SDK) | 폰의 BLE 라디오 필요 |
| **PASE** (setup code 기반 세션) | **플랫폼 커미셔너** | setup code(QR/수동코드)로 PASE 수립 |
| Wi-Fi/Thread 네트워크 프로비저닝 | **플랫폼 커미셔너** | BLE로 자격증명 주입 → 기기 온넷 |
| 플랫폼 fabric OpCred 발급 | **플랫폼 커미셔너** | Apple Home / Google Home fabric의 NOC |
| **OmniHub fabric OpCred 발급** | **matter.js (서버, IP 경유)** | ⟵ **OmniHub의 신원 발급은 폰이 아니라 서버가 한다** |

흐름: 모바일 앱이 플랫폼 SDK로 BLE→네트워크 프로비저닝을 마치면, **플랫폼이 앱에 넘겨준 credential**을 `POST /api/devices/commission` 으로 Gateway에 넘긴다 → matter.js가 **IP로 세컨드 어드민 커미셔닝**(자기 fabric의 NOC 발급). **matter.js는 IP 전용 유지**(`MATTER_DISABLE_BLE=true`, §83), BLE/네트워크 프로비저닝은 앱/플랫폼이 전담하므로 §83의 "신규 Wi-Fi/Thread 기기 커미셔닝 불가" 한계가 **앱 경유로 해소**된다.

> **⚠️ 2026-07-28 정정 — 구 "앱이 window 를 열어 임시 pairing code 를 얻는다" 서술 폐기.** 실제로는 iOS·Android 모두 **플랫폼이 3P 에코시스템 위임을 위해 credential 을 직접 앱에 건네준다**(Android 는 Play Services 가 window 재개방까지 대신 수행). 앱이 window 를 열 필요가 없다. 또한 **credential 의 종류가 플랫폼별로 다르다** — iOS 는 불투명 payload 문자열, Android 는 `passcode`(정수)+`ip`+`port` 이며 **Android 는 discriminator 를 주지 않아 pairing code 로 표현 불가**하다. 계약·근거 정본 = `svc-matter.md DM2 §1`(플랫폼 credential 계약 정정 노트).

→ **사용자가 명명한 "Operational Credential Provisioning"은 OmniHub 측에서 matter.js(서버)가 IP로 수행**한다. 폰이 OmniHub의 NOC를 직접 발급하지 않는다.

### 1.2 폰-네이티브 커미셔너(Model B)를 채택하지 않은 근거

대안 B = 모바일 앱이 OmniHub의 **fabric까지 직접** 커미셔닝(BLE+PASE+OmniHub OpCred를 폰이 발급). 미채택:

- **결정적 판별자**: 기기는 평시 운영을 위해 **어차피 matter.js가 IP로 도달 가능**해야 한다. 따라서 A의 "서버 세컨드 어드민(IP)"은 B 대비 **IP 도달성 추가 비용이 0** — B의 유일한 상상 가능 우위가 소멸한다.
- **B의 추가 비용(실재)**: OmniHub CA 개인키를 **폰에 두거나**, 폰→백엔드 **CSR 서명 서비스**(폰이 CSR을 OmniHub 백엔드로 전달→백엔드가 NOC 서명→반환)를 새로 구축해야 한다. A는 CA·신원 발급이 전부 서버(matter.js)에 머물러 이 표면이 없다.
- 결론: **A가 더 단순하고 안전**. B는 고려했으나 기각.

### 1.3 네이티브 측 구현 고려사항

- **iOS = MatterSupport 프레임워크**: `MatterAddDeviceRequest` + `MatterAddDeviceExtension`. OS 커미셔너가 BLE·PASE·네트워크 프로비저닝을 수행한 뒤, extension 의 `commissionDevice(in:onboardingPayload:commissioningID:)` 로 **원본 onboarding payload 문자열을 그대로 앱에 전달**한다. 앱은 그 값을 변환 없이 `{pairing_code}` 로 POST 한다(OmniHub fabric 합류는 matter.js가 IP로). **✅ 라이브 검증 완료** — `MT:` QR 경로 실기기 성공(커밋 `bd22e9e`).
- **Android = Home Mobile SDK(Play Services)**: `CommissioningClient` + `CommissioningService`. Play Services 커미셔너가 BLE+PASE+네트워크 프로비저닝을 수행하고 **Google Home fabric 합류 후 commissioning window 를 재개방**한 다음, `onCommissioningRequested(metadata)` 로 앱에 넘긴다. 가용 값 = `passcode`(long) · `networkLocation.{ipAddress, port}` · `deviceDescriptor.{vendorId, productId, deviceType}`. **discriminator 는 없다** → `{passcode, ip, port}` 필드군으로 POST(정본 `svc-matter.md DM2 §1`). 앱 책임: link-local(`fe80::/10`) 제외 + IPv6 zone suffix(`%30`) 제거, 사용 가능한 IP 가 없으면 주소 생략(서버 mDNS 폴백).
- **Capacitor 커스텀 플러그인 필요**: 위 플랫폼 API는 웹뷰에서 직접 못 부른다 → **네이티브 커스텀 플러그인**으로 감싸 웹(`@omnihub/ui` 커미셔닝 UI)에서 호출하고, 결과 credential 을 받아 Gateway로 POST.
- **인가**: 커미셔닝은 **`omnihub:resident`**(2026-06-22 critical→resident 하향, `auth.md §2.5`)라 모바일은 **별도 critical 승급 없이** 수행한다(BLE/네트워크 프로비저닝은 네이티브 담당, 인가 승급 불요).
- **결과 수신**: 모바일은 **`GET /api/devices/commission/{commission_id}` 폴링이 정본**이다(2026-07-28). `POST` 의 `202` 는 접수일 뿐이므로, OS 통지(`sendCommissioningComplete()` / extension 정상 반환)는 `status:"ready"` 확인 후에만 호출한다. 권장 2~3초 간격·상한 90초. WS `commissioning_result` 푸시(`frontend.md §10`)는 웹·월패드 경로이며 모바일에서는 선택(토스트용).

### 1.4 ⚠️ 구현 시 확인할 열린 항목 (에스컬레이션 대상 아님)

- ~~**플랫폼 SDK가 "window 개방 + pairing code 추출"을 신뢰성 있게 허용하는가**~~ → **✅ 종결(2026-07-28) — 리스크 자체가 오전제였음.** 플랫폼이 credential 을 직접 앱에 건네주므로 앱이 window 를 열 필요가 없다(iOS = onboarding payload 전달, Android = Play Services 가 window 재개방 후 passcode+IP+port 전달). 근거 = Google multi-admin 문서·공식 샘플앱 `AppCommissioningService.kt`(discriminator 미사용 `awaitEstablishPaseConnection(ip, port, passcode)`) · Apple `MatterAddDeviceExtensionRequestHandler`. iOS 는 실기기 라이브 검증 완료. 계약 정본 = `svc-matter.md DM2 §1`.
- **Android 경로 실기기 검증 미완**: 계약·서버 구현은 확정됐으나 Play Services → 우리 서버 왕복은 실단말 미검증이다. 특히 ⓐ Play Services 가 보고하는 IP 가 서버에서 라우팅 가능한 대역인지(link-local 비율) ⓑ 재개방 window 의 유효 시간이 서버 커미셔닝 60초 예산과 맞는지 실측 필요. **구현 시점 리스크로 등록**(설계 차단 아님).

---

## 2. Presence 전달 (재실 보고)

### 2.1 메커니즘은 확정 — 본 절은 네이티브 빌드 고려사항

정본: **`svc-gateway.md` 재실 §·기기 presence 토큰 §** · `presence.md`(분석·근거 레이어) · `DESIGN.md G2`. 결정 = **옵션 1(앱 BSSID 자가보고 + TTL), 2026-06-21 확정**. 인프라(기기 presence 토큰·heartbeat 라우트·Gateway 단일 writer·`presence_devices`)는 **구현 완료**. 여기서는 모바일 네이티브가 짊어지는 부분만 정리한다.

### 2.2 등록 → 토큰 발급 → 하트비트

1. **등록**(`POST /api/presence/device/register`, 일반 JWT 인증): Gateway가 장수명 **불투명 기기 presence 토큰** 발급, `presence_devices`(SQLite 해시→user_id) 저장.
2. **하트비트**(`POST /api/presence/heartbeat`, 본문 `{present:true}`): **Tyk keyless + `X-Presence-Token`**로 전송 → 단기 JWT·refresh **무의존**(재로그인 없음, `/ws` OTT 선례와 동형).
3. Gateway 단일 writer가 보고 flag + TTL 만료로 `state:home:presence` Hash 갱신 + 전환 시 `event:home:presence_updated`.

### 2.3 네이티브 측 구현 고려사항

- **BSSID 읽기 + 위치 권한**: 자가보고 식별자는 SSID가 아니라 **접속 AP의 BSSID(MAC)** — SSID는 비고유(`presence.md §5`). iOS `NEHotspotNetwork.fetchCurrent`(14+) / Android `WifiInfo.getBSSID()`로 읽으며 **둘 다 위치 권한 필요**(이미 요구). 메시/다중 AP·2.4G/5G 대비 **홈 BSSID 집합**(`presence_devices.home_bssids`)을 등록하고 앱이 **로컬 매칭** 후 하트비트.
- **홈 BSSID 집합 조립 = A(SSID-그룹 기회적 확장)** (정본 `frontend.md §12-2`): 앱은 한 번에 접속 AP 하나의 BSSID만 보므로 메시/다중 AP 세대에서 집합이 불완전→false-away 위험. 규칙 = **등록 시 현재 BSSID + 그 SSID 저장 → 이후 presence ON·앱 포그라운드에서 같은 SSID의 새 BSSID 관측 시 자동으로 집합에 추가**(SSID는 보안 식별자 아닌 **그룹핑 힌트**). 확장분은 authed 포그라운드 경로로 `home_bssids`에 upsert 동기. **공유기 교체(SSID 변경)=재등록 프롬프트.** → 이 기회적 확장은 §3.3의 브리지 사용 경계에 **포그라운드 평상시 1건을 추가**한다(재설정 순간 외).
- **iOS 백그라운드 실행 제약(핵심 난점)**: iOS는 앱 백그라운드 주기 실행을 강하게 제한 → 신뢰성 있는 주기 하트비트가 어렵다. **지오펜스(region monitoring ~100m)를 OS-특권 wake 보조로만** 사용해 하트비트를 촉발(집 단위 정밀 판정용 아님 — 어디까지나 wake 트리거). exit는 1차적으로 **하트비트 침묵 TTL(기본 30분)**로 추론하므로 off-network exit 전송 불요.
- **Android**: foreground service / WorkManager로 wake 의존이 약함(상대적으로 수월).
- **토큰 보안 저장**: `X-Presence-Token`은 **Keychain(iOS) / Keystore(Android)**에 저장. 장수명·불투명 토큰이므로 평문 보관 금지.
- **권한 등급**: 백그라운드 Location 권한 필요(D21-7 "권한 0"에서 상향). 사용자 온보딩에서 권한 사유 안내 필요.
- **추정 재실·저위험**: 보안성 판단에 사용 금지(건물 단위 정밀도·지나가다 오탐). 소비자 타이밍 하드코딩 금지(exit 전환 지연 가변).

### 2.4 후속 무비용 업그레이드 여지

옵션 2(서버 스캐너, exit ~180초)는 seam(`state:home:presence`) 덕에 **생산자만 교체**하는 무비용 후속 업그레이드(`presence.md §1.1·§7`). 채택 시 **앱 백그라운드 부담은 오히려 감소**(스캐너가 등뼈, 앱은 폴백 하트비트로 경량화). 모바일 측 설계를 이 방향과 충돌 없게 유지.

---

## 3. 모바일 웹 프론트엔드 연동 (Capacitor 브리지)

### 3.1 산출물 = 웹 자산 + 네이티브 셸

정본: **`frontend.md §1·§12·§199`**. 모바일 앱 = `frontend/mobile`(Vite+React) **웹 빌드를 Capacitor가 래핑**한 네이티브 바이너리. 공유 UI·로직은 `@omnihub/ui`(R1 로직공유/인스턴스앱소유)에서 소비. 단일 SPA 반응형·PWA 오프라인 방식은 폐기됨(§199).

### 3.2 네이티브 vs 웹 능력 분할

| 능력 | 담당 | 브리지 |
|---|---|---|
| UI·라우팅·chat·기기 제어 | **웹**(`@omnihub/ui` + `frontend/mobile`) | — |
| Matter 커미셔닝(BLE/PASE/네트워크) | **네이티브** | 커스텀 Capacitor 플러그인(§1.3) → pairing code 반환 |
| presence wake·BSSID 읽기·하트비트 | **네이티브** | 커스텀 플러그인 + 백그라운드 task(§2.3) |
| critical 승급(기기 삭제 등) | **웹** | 비밀번호 재입력(PASSWORD elevate)·step-up 인터셉터 — 생체/Passkey 미사용(`frontend.md §12-1`, 2026-06-30) |
| 기기 아이콘·정적 자산 | **로컬 번들**(오프라인) | 런타임 URL 의존 불가(`frontend.md §172`) — `packages/device-canon` 동봉 |

### 3.3 웹↔네이티브 브리지 동작 (정보 상호 전달)

웹(웹뷰의 React)과 네이티브는 **Capacitor 브리지**로 통신하며, 오가는 데이터는 **전부 JSON 직렬화**(바이너리는 base64). 전달 방식은 **두 가지뿐**:

- **① 웹 → 네이티브 (요청/응답)**: 웹이 커스텀 플러그인 메서드를 호출하고 `await`로 결과 수신. 예: `const { pairingCode } = await OmniMatter.commissionDevice({ setupCode })` ← 네이티브가 BLE/PASE 수행 후 `call.resolve({pairingCode})`.
- **② 네이티브 → 웹 (이벤트 푸시)**: 네이티브가 비동기 사건을 웹에 알림. 웹은 `addListener('event', cb)`로 구독. 예: 커미셔닝 진행 단계(`commissioningProgress`).

커스텀 플러그인 = TS 인터페이스 + Swift/Kotlin 구현 한 쌍(웹뷰에서 직접 못 부르는 BLE·Matter SDK·BSSID를 감쌈).

**★ 브리지는 한 벌·네이티브 구현은 두 벌 (공수 산정 직결).** Capacitor의 "한 번 작성"은 **웹 UI/로직·JS 브리지 호출부·플러그인 인터페이스(TS)까지**다 — iOS/Android 양쪽 웹뷰에서 동일 실행. 그러나 **플러그인 *구현*은 플랫폼당 한 번씩 총 두 벌**: 같은 `commissionDevice()` 시그니처라도 안쪽은 **iOS=Swift**(MatterSupport 익스텐션·`NEHotspotNetwork`·`BGTaskScheduler`) / **Android=Kotlin**(Home Mobile SDK `CommissioningService`·`WifiInfo.getBSSID`·foreground service/WorkManager)로 **전혀 다른 플랫폼 SDK**를 부른다. 권한 선언(`Info.plist` vs `AndroidManifest.xml`)·빌드/서명(Xcode provisioning vs Gradle keystore)도 플랫폼별. 하필 우리 두 네이티브 능력(커미셔닝·presence 백그라운드)이 **iOS/Android 차이가 가장 큰 영역**이라(특히 백그라운드 실행: iOS 강한 제약 vs Android 상대 수월 — §2.3), 네이티브 작업은 **플랫폼당 별도 구현·검증**으로 산정한다.

**★ 핵심: 모든 정보가 웹뷰를 거치지 않는다.** 백그라운드에선 웹뷰가 잠들어 있어, 일부 통신은 **네이티브가 Gateway와 직접** 수행한다(브리지·웹 무관). 능력별 정보 경로:

| 능력 | 정보 경로 | Gateway에 HTTP를 치는 주체 |
|---|---|---|
| 일반 제어·chat | 웹이 직접 `fetch`(JWT) | **웹** |
| 커미셔닝 | 웹(버튼)→네이티브(BLE/PASE)→pairingCode 반환→웹이 `POST /commission` | **웹** (네이티브는 pairingCode만 핸드오프) |
| presence 하트비트 | **네이티브 백그라운드 task가 직접** `POST /heartbeat` | **네이티브** (웹뷰 잠듦) |
| critical 승급(삭제 등) | 웹(비밀번호 모달)→`elevate`→원요청 재개 | **웹** (네이티브 생체 미사용) |

**presence 라이프사이클 (브리지 사용 경계 — 확정 멘탈 모델):**

1. **포그라운드 핸드오프(브리지 사용)** — **웹이 `POST /api/presence/device/register`를 친다**(웹뷰 안에 aib-auth Browser SDK 세션=JWT 보유). 응답으로 받은 `X-Presence-Token`을 **브리지로 네이티브에 넘겨** Keychain/Keystore 저장. 함께: 네이티브가 현재 BSSID를 읽어 웹에 반환→`home_bssids` 등록, 백그라운드 Location 권한·하트비트 task·지오펜스 wake 기동.
2. **백그라운드 정상 운영(브리지 미사용)** — 네이티브가 저장된 토큰으로 **직접** `POST /api/presence/heartbeat`(`X-Presence-Token`, Tyk keyless). 웹·브리지 **무관**. 이것이 토큰을 keyless로 설계한 이유(백그라운드 네이티브가 단기 JWT·refresh 없이 보고).
3. **포그라운드 평상시 — 기회적 BSSID 확장(브리지 사용)** — presence ON·앱 포그라운드 중 같은 등록 SSID의 **새 BSSID 관측 시 자동 집합 추가**(메시/다중 AP 커버, §2.3 조립 A). authed 포그라운드 경로로 `home_bssids` upsert. 재설정 이벤트는 아니지만 브리지(네이티브 BSSID 읽기→웹 동기)가 쓰이는 순간.
4. **재설정 시 브리지 재사용** — 공유기 교체(SSID 변경=재등록 프롬프트)·재로그인·토큰 회전.

→ **register는 웹이 치고 토큰만 브리지로 네이티브에 핸드오프**한다(네이티브가 직접 register 호출하지 않음). presence에서 브리지는 "셋업·핸드오프 + 포그라운드 기회적 확장"의 포그라운드 순간들에만 쓰이고, **백그라운드 하트비트는 네이티브 단독**이다.

### 3.4 연동 고려사항

- **인증**: 모바일은 `aib-auth` **Browser SDK 비밀번호 로그인만**(Passkey/생체·MFA 미지원 — 2026-06-30 단순화 `frontend.md §12-1`). **개인 세션 신원**(주머니 속 개인비서) → **chat PIN 위임 불요**(월패드와 대조, `frontend.md §12·§68`). **프로필·민감정보 surface는 모바일에 없음**(웹 전용 → §9-B 마스킹 N/A).
- **critical 승급**: 개인 모바일은 **비밀번호 재입력**(PASSWORD elevate·step-up 인터셉터)으로 critical 수행(`frontend.md §96·§12-1`, 2026-06-30 — 생체/Passkey 미사용). 공용 월패드와 달리 critical 지원.
- **WS·trace**: 전역 WS 레인·구조화 로그는 웹과 동일 계약 재사용(클라이언트 전용 중복 구현 금지, §248). correlation/request-id 전파는 로깅 규격 동일.
- **평면도 미오서링**: 모바일은 평면도 오서링 미수행 → 평면도 템플릿 **미번들**(`frontend.md §173`).
- **빌드 핀**: `@omnihub/ui` 워크스페이스(`*`), auth Browser SDK는 운영 핀(현 `^0.17.0` — username 로그인·refresh httpOnly 쿠키, `auth.md §2.10`). Capacitor 플러그인은 네이티브 빌드 파이프라인(Xcode/Gradle)에 종속 — 웹 dist 빌드와 별개 단계.

### 3.5 ⚠️ 미착수 트랙

**구현 페이징 (정본 `frontend.md §12` 구현 순서 노트, 2026-06-29 확정):** 현재 `frontend/mobile` 스캐폴드는 **plain Vite React 웹(웹/PWA)으로 먼저 착수** — 일반 앱 표면(제어·chat + 슬림 설정)을 웹 스택으로 세운다. **Capacitor 네이티브 래핑 + 단말 하드웨어 의존 임무(§1 커미셔닝 플러그인·§2 presence 백그라운드)는 후속 네이티브 트랙(post-MVP)으로 이연**한다. 즉 본 문서의 "Capacitor 네이티브 래핑" 형상은 **최종 정본 형상**이고, 차이는 *구현 시점*뿐이다(그 사이 커미셔닝 개시는 비활성, 대시보드 미할당 배지·`commissioning_result` 토스트로만 노출). 현 스캐폴드는 **셸 스켈레톤**(탭 골격) 수준이며 위 네이티브 브리지는 **미착수**. 본 문서는 그 착수 전 고려사항 정리이고, 화면 사양 정본은 `frontend.md §12`다.
