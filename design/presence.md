# 재실(Presence) 판정 — 분석·근거·옵션 (D23-2 G2)

> **이 문서의 성격 (정본 경계):** 본 문서는 재실 판정의 **분석·근거·참조모델·옵션 트레이드오프**를 보존하는 *결정 지원 레이어*다. **확정 스펙(메커니즘·키·라우트)은 여기서 재서술하지 않는다** — 정본은 `svc-gateway.md` 재실 판정 § + 기기 presence 토큰 § + `DESIGN.md` G2 행이며(D2 "같은 데이터를 두 곳에서 관리하지 않는다"), 본 문서는 그것을 **참조**한다. 옵션 결정이 확정되면 그 결과만 정본 스펙에 반영하고, 본 문서는 근거 기록으로 남는다.
>
> 작성: 2026-06-18. 트리거: G2(2026-06-13 지오펜스 → 2026-06-18 SSID+TTL 개정) 이후 "HA는 어떻게 하나"를 깊이 조사하며 누적된 분석을 통합.

---

## 1. 현재 상태 = ✅ 확정 (2026-06-21 — 옵션 1 + BSSID 보정)

- **판정 메커니즘 = 옵션 1(앱 자가보고 + TTL)로 확정**(§6). 결정은 1 vs 2 단일 축(exit 지연)으로 수렴했고, 옵션 1→2가 seam 덕에 무비용 후속 업그레이드(§1.1)라 **한 방향 문이 아니므로** 가장 단순한 옵션 1로 시작한다. 옵션 2(서버 스캐너, exit ~180초)는 exit 지연(~30분)이 실사용상 거슬릴 때의 결정적 개선책으로 보류(§7 윤곽 보존). 옵션 3=옵션 2의 진화 종착지.
- **확정 메커니즘**: 모바일 앱이 **현재 BSSID가 등록 홈 BSSID 집합에 속하는 동안 주기 하트비트**로 재실 보고(`/api/presence/heartbeat`, `X-Presence-Token`, Tyk keyless), **외출 = 하트비트 침묵 last-seen TTL(기본 30분) 추론**. 지오펜스는 iOS wake 보조(~100m)로만. Gateway 단일 writer가 `state:home:presence`. — **정본 스펙은 `svc-gateway.md` 재실 §**(본 문서는 근거·분석 레이어, 스펙 재서술 금지).
- **확정·유지되는 인프라**: presence **인프라**(기기 presence 토큰·heartbeat 라우트·Gateway 단일 writer·`presence_devices`)는 구현 완료이며 옵션 2 업그레이드 시에도 그대로 재사용된다(생산자만 교체).
- **SSID → BSSID 보정 확정**: SSID 충돌 문제(§5)로 자가보고 식별자를 **SSID → BSSID(집합)로 확정 보정**(`presence_devices.home_bssids`, 앱 로컬 매칭). 옵션 2 채택 시에도 폴백 경로에 유지.
- **추정 재실·저위험 등급** — 보안성 판단(빈집 전제 개방 등)에 사용 금지. **exit 전환 지연은 메커니즘 의존(가변)** — 소비자 타이밍 하드코딩 금지(§1.1).

### 1.1 seam 규약 — 옵션 1→2 무비용 업그레이드의 근거 (생산자/소비자 분리)

> **요지:** presence 서브시스템은 `state:home:presence`에서 **생산자/소비자가 깔끔히 분리**되어, 소비자·신원·agnostic 인프라는 메커니즘과 무관하다. **옵션 1→2 업그레이드 시 생산자만 교체**된다 — 이것이 옵션 1을 "한 방향 문이 아닌" 안전한 시작점으로 만든 결정 근거다(§6).

```
[생산자 = 신호원/판정 메커니즘]  ──쓰기──▶  state:home:presence (present: bool)
   ✅ 옵션 1 확정 (옵션 2 시 교체)            event:home:presence_updated
                                                      │ 읽기
                                                      ▼
                                        [소비자 = 자동화(source:home)·UI·외출절전]
                                                ✅ 메커니즘 무관
```

- **seam = `state:home:presence`** (Gateway 단일 writer 소유). 이 출력 계약 위/아래로 책임이 갈린다.
- **지금 구현 가능 (메커니즘 무관)**: ① `state:home:presence` Hash 출력 계약 + `event:home:presence_updated` ② 트리거 `source:"home"`(entity_id=user_id|`"household"`) DSL ③ **기기 presence 토큰·등록·`presence_devices`(token↔user) 신원 레이어 — 옵션 1/2/3 전부 재사용**(옵션 2 스캐너는 같은 row에 `mac` 덧붙일 뿐) ④ 이를 소비하는 자동화 룰·"외출 절전"·재실 표시 UI.
- **옵션 1 생산자 = 정본 구현**: 옵션 1 생산자가 이미 코드에 존재(Gateway P3)하므로, 그대로 두고 end-to-end로 돌리며 소비자를 붙인다(`decoupled-development-strategy.md` 정합).
- **옵션 2 업그레이드 시 바뀌는 것 = 생산자만**: heartbeat 라우트 의미(앱-push → 서버 스캔) · 단일 writer의 exit 판정(TTL 30분 → consider_home 180초) · `presence_devices` 스키마(`mac` 추가) · 앱 동작 · 신규 스캐너 컴포넌트. (BSSID 보정은 옵션 1에서 이미 반영 — §9.)
- **⚠️ 소비자 필수 전제 — 타이밍 하드코딩 금지**: exit 지연이 메커니즘별 **180초~30분**으로 가변(§6). "외출 즉시 X" 같은 시간 민감 자동화를 특정 지연값에 묶지 말 것. posture에 **"전환 지연 가변(메커니즘 의존)"**을 더해 설계한다(추정 재실·저위험과 함께).

---

## 2. 참조 모델: Home Assistant `device_tracker`

OmniHub 재실 설계의 기준점. HA는 이 문제를 가장 성숙하게 다루며, 핵심 통찰은 **단일 소스에 의존하지 않고 서버측 신호와 앱측 신호를 융합**한다는 점이다.

### 2.1 두 엔티티 클래스 (소스 타입)
`device_tracker`는 단독 추가 불가한 **빌딩블록 통합** — mobile_app·unifi·nmap 등이 제공. 두 클래스로 갈린다:

| | **ScannerEntity** | **TrackerEntity** |
|---|---|---|
| `source_type` | `router`(기본), `bluetooth`, `bluetooth_le` | `gps`(기본) |
| 식별 | **IP 네트워크 접속 + MAC** | lat/long 좌표 |
| 필수 속성 | `is_connected`(+`mac_address`·`ip_address`·`hostname`) | `latitude`·`longitude`·`in_zones` |
| 상태 | 접속=zone 이름(`home`) / 미접속=`not_home` — **이진(임의 zone 불가)** | `in_zones` 첫 zone / `home` / `not_home` — **임의 zone 가능** |
| 판정 주체 | **서버(HA)가 LAN/공유기 스캔** — 앱 무관 | **기기가 위치를 HA로 push** |

소스 타입 enum 전체: `gps`, `router`, `bluetooth`, `bluetooth_le`.

### 2.2 `consider_home` — 디바운스
- **기본 180초.** 마지막으로 본 뒤 이 시간 경과해야 `not_home` 전환.
- 존재 이유: nmap_tracker 문서가 명시 — "**현대 스마트폰은 유휴 시 WiFi를 끈다. 이런 단순 트래커는 단독으로는 신뢰성이 떨어질 수 있다.**" 절전 중 일시 이탈을 away로 오판하지 않으려는 장치.

### 2.3 컴패니언 앱(GPS/TrackerEntity)
- **지오펜스 zone enter/exit** 시 업데이트 전송. iOS=significant location change(~15분/500m)+region monitoring+iBeacon, Android=Fused Location(1~3분)+최대 100 지오펜스.
- **전달 경로**: "기기→HA 인스턴스 직접 또는 HA Cloud 경유, 앱 Connection 설정의 URL에 의존." → **off-network에서 internal URL만 있으면 위치 업데이트가 닿지 못한다**는 것은 **네트워킹 추론**이다(컴패니언 문서는 "zone exit가 인터넷 연결을 요구하는지 명시하지 않음" — 문서 단언 아님).

### 2.4 Person 융합 — 우선순위 (★ 핵심)
한 사람에 여러 트래커가 묶일 때 HA의 해소 규칙:
- **집에 있을 때**: stationary(router/BT) 트래커가 `home`이면 그게 우선(가장 최근 갱신).
- **밖에 있을 때**: GPS 우선, stationary는 폴백.
- **충돌**: GPS=`not_home`인데 router=`home`이면 → **두 stationary가 모두 `not_home`이 될 때까지 home으로 간주**(느린 네트워크 트래커발 false-away 방지).
- 공식 권고: stationary 트래커 `consider_home`은 가능한 낮게.

→ HA의 견고함 = **router(집에 있음의 확실한 진실) + GPS(나감·zone의 정밀)를 "home 안정성 우선"으로 융합**.

---

## 3. exit(외출) 분석 — LAN-only로 가능하다

초기에 "off-network에서 exit를 전송할 수 없으니 TTL 추론뿐"이라 본 것은 **앱-push 경로만 본 좁은 프레이밍이었다**(정정됨):

- **HA의 견고한 LAN-only exit는 ScannerEntity(서버 스캔) 덕분**이다. 폰이 WiFi에서 떨어지면 서버 스캔이 더는 못 봄 → `consider_home`(180초) 후 `not_home`. **off-network 전달 불필요.**
- 앱-GPS push 경로는 외부 도달 URL이 있어야 away를 전달(§2.3, 추론) — 이건 *보조*일 뿐, **LAN-only 재실의 등뼈는 서버측 스캔**이다.
- **결론**: exit는 LAN-only로 가능하다. OmniHub가 TTL 추론에 머문 진짜 이유는 "원격 불가"가 아니라 **서버측 스캐너가 없어서**다(§4 토폴로지).

---

## 4. OmniHub가 HA와 갈라지는 제약들

HA의 서버측 스캐너 모델을 그대로 못 가져오는 이유:

1. **Tyk 토폴로지**: 전 트래픽이 Tyk 경유 → Gateway가 보는 source IP = Tyk(클라 IP 아님, G2 최초 발견). Gateway는 컨테이너라 **LAN/ARP 가시성이 없다** → nmap식 스캔을 Gateway가 직접 못 함.
2. **앱은 자기 WiFi MAC을 못 읽는다**: iOS는 `02:00:00:00:00:00` 고정 반환(iOS 7~), Android도 상수 반환(6+)+SSID별 랜덤(10+). → "앱이 자기 MAC 보고"는 **불가능**. (HA는 사용자가 MAC을 수동 등록/지정해 해결 — 소비자 UX 나쁨.)
3. **MAC 랜덤화**(뉘앙스): ScannerEntity는 MAC 식별. **홈 SSID 1개에 대한 per-network MAC은 대체로 안정적**이라 HA 사용자 대다수가 router 트래커를 잘 씀 — iOS 18 "Rotating"(주기 회전)만 깨뜨림. (앞서 이 위협을 과대평가했음을 정정.)
4. **원격 접근 미도입**(기확정): 네이티브 푸시·터널링 미도입, 메신저 릴레이 대체 → Gateway는 LAN 전용·외부 URL 없음. (그래서 앱-GPS push exit 경로는 우리에겐 닫혀 있음.)
5. **dev 검증 한계**: 검증 env(macOS+OrbStack)는 호스트 WiFi LAN을 컨테이너가 ARP로 못 볼 공산 — **matter mDNS(lo0 미지원)와 같은 부류**. 스캐너는 사실상 **실배포 어플라이언스에서만 검증** 가능, dev는 mock 스캔 한정.

---

## 5. SSID는 고유하지 않다 → BSSID, 그리고 스캐너 물리 멤버십

**SSID(네트워크 이름)는 고유하지 않다** — 흔한 이름(ISP 기본·"iptime" 등) 충돌 + 동일 SSID 로그 AP가 trivial. SSID만으로 "진짜 우리 집"을 판정 불가.

- **네트워크 신원 = BSSID**(접속 AP의 MAC). iOS `NEHotspotNetwork.fetchCurrent`(14+) / Android `WifiInfo.getBSSID()`로 **읽기 가능**(둘 다 위치 권한 필요 — 우리가 이미 요구). 자가보고 경로는 SSID가 아니라 **BSSID(집합) 매칭**이어야 한다.
  - 메시/다중 AP·2.4G/5G → **BSSID 집합** 등록. 공유기 교체 → 재등록 경로. BSSID 스푸핑은 가능하나 저위험이라 수용.
- **스캐너 경로는 더 강하다**: 스캐너가 기기의 바인딩된 MAC을 **자기 홈 LAN에서 관측 = 그 기기가 물리적으로 홈 네트워크에 있음**. 이름 충돌이 개입할 여지 없음.
  - **정밀 정정**: 이는 "*어떤 기기*가 LAN에 있다"의 증명이다. "*어느 사용자*인가"는 여전히 **MAC↔user 바인딩의 신선도**에 의존한다 — iOS Rotating으로 재바인딩 사이에 MAC이 회전하면 스캐너는 **귀속 불가한 MAC**을 보게 됨(=false-away). 즉 충돌(collision)엔 무적이나 **귀속(attribution)까지 무적은 아니다**.

---

## 6. 옵션 트레이드오프 (★ 결정 = 옵션 1, 2026-06-21)

| | **옵션 1: 앱 자가보고 + TTL** | **옵션 2: 스캐너 사이드카** | **옵션 3: 하이브리드(HA Person식)** |
|---|---|---|---|
| 재실 등뼈 | 앱 SSID(→BSSID) 하트비트 | 서버 ARP/nmap 스캔(MAC) | 스캐너=등뼈 + 지오펜스=away 정밀 |
| exit 지연 | ~30분(앱 백그라운드 천장) | ~180초급(consider_home) | ~180초급 |
| 신규 인프라 | 없음 | 호스트넷 스캐너 컴포넌트 | 스캐너 + 융합 로직 |
| 신원 | 인증 토큰(깔끔) | MAC 바인딩(귀속 신선도 의존) | 토큰 바인딩 + 융합 |
| dev 검증 | 가능 | 실배포만(§4.5) | 실배포만 |
| 주 약점 | exit 지연 김 | iOS Rotating 귀속 드리프트·토폴로지 | 복잡도 최고 |

- **HA 골드 스탠다드 = 옵션 3**(스캐너 등뼈 + 융합).
- **✅ 결정 = 옵션 1 (2026-06-21).** 결정은 **1 vs 2 단일 축(exit 지연)**으로 수렴 — 옵션 1은 신원 더 깔끔(토큰 vs MAC 귀속 드리프트)·신규 인프라 0·dev 검증 가능, 유일 약점=exit ~30분. 옵션 2의 유일 우위=exit ~180초이나, seam(§1.1)이 옵션 1→2를 **생산자만 교체하는 무비용 후속 업그레이드**로 보장(온프렘 호스트 존재로 `network_mode: host` 스캐너 배포 실재 가능)하므로 **한 방향 문이 아니다** → 가장 단순한 옵션 1로 시작. exit 지연이 '외출 절전' 등에서 실사용상 거슬리면 옵션 2가 결정적 개선(§7 윤곽 보존). 옵션 3은 옵션 2의 진화 종착지.

---

## 7. 스캐너 사이드카 — 후보 설계 스케치 (⚠️ PENDING, 미채택)

> 옵션 2/3가 **선택될 경우에 한해** 적용. 현 시점 미채택 — 전체 구현 스펙이 아니라 **설계 윤곽**이다.

### 7.1 IP-브릿지 바인딩 (앱이 자기 MAC을 못 읽는 문제 우회)
앱이 **읽을 수 있는 것 = 자기 LAN IP**. 이를 스캐너의 ARP(IP→MAC)와 다리 놓는다:
```
바인딩 시점(앱 포그라운드·인증·홈 WiFi):
  앱 보고 = { LAN IP, SSID, BSSID(들) }
  스캐너가 IP→MAC을 자기 홈 LAN에서 해석/확인  ← "진짜 집"임을 물리적으로 증명
  그 confirmed 순간에:
    · MAC ↔ user_id 바인딩       (스캐너 추적용, presence_devices 확장)
    · 홈 BSSID 집합 등록          (자가보고 폴백 경로의 매칭 기준)
```
Tyk 소스-IP 문제는 비껴감 — 앱이 **본문에 IP를 명시 보고**(소스 IP 의존 안 함).

### 7.2 사람↔기기 바인딩 시점
- **가장 이른 시점** = 인증 후 **홈 WiFi에서 앱이 처음 포그라운드로 뜬 순간**. (오프넷 등록 시 바인딩은 첫 홈-WiFi 세션까지 지연 → 그동안 `binding_pending`, 폴백 SSID/BSSID 하트비트로 커버.)
- **갱신** = 홈 WiFi 포그라운드 세션마다(기회적, DHCP 갱신·MAC 회전 드리프트 보정).
- 신원은 **바인딩 순간의 인증 토큰**이 운반(스캐너는 MAC만 봄·사람 모름). MAC→user 매핑은 Gateway 단독 소유.

### 7.3 모바일 앱이 할 일 (스캐너 모델)
스캐너가 등뼈를 맡으므로 **앱 백그라운드 부담은 오히려 감소**:
1. 등록/바인딩(포그라운드·인증·홈 WiFi): SSID+BSSID+**LAN IP 보고**.
2. 기회적 재바인딩: 홈 WiFi 포그라운드마다 IP 재보고 → MAC 갱신.
3. 고정 MAC 안내: iOS 18 "비공개 Wi-Fi 주소 → 고정"·Android 동등을 홈 네트워크에 대해 설정(세션 간 MAC 안정).
4. (축소) 폴백 하트비트: 기존 SSID(→BSSID) 자가보고를 바인딩 미완·MAC stale·스캐너 부재 구간 안전망으로만 경량 유지.
5. 해제: 로그아웃·기기 해제 시 MAC↔user 삭제.

앱이 **안 해도 되는 것**: 자기 MAC 읽기(불가)·신뢰성 백그라운드 하트비트(스캐너 대체)·백그라운드 위치 상시(지오펜스는 옵션 3 away 정밀화 옵션으로만).

### 7.4 백엔드 윤곽
- 신규 `omnihub-presence-scanner`: **호스트 네트워크 컨테이너**(`network_mode: host` 또는 NET_RAW+macvlan, L2/ARP 접근). 주기 ARP/nmap → 관측 MAC 집합 발행. **사용자 개념 없음**(MAC만 — 관심분리).
- Gateway: MAC→user 매핑 + **consider_home식 디바운스**(HA 180초 차용) → `state:home:presence` 단일 writer(기존 구조 무변경).
- `presence_devices`(db-schema §2.4)에 `mac`·`home_bssids` 컬럼 확장 필요.

### 7.5 보안 자세
앱 IP 자가보고 → 악의적 사용자가 타인 IP 주장으로 그 MAC을 자기에 바인딩 가능. 단 presence는 **추정 재실·저위험**(보안 판단 금지)이라 수용 — 기존 posture 일관.

---

## 8. 보안·프라이버시 posture (모든 옵션 공통)
- **추정 재실 등급** — 빈집 전제 개방 등 보안성 판단에 사용 금지(건물/네트워크 단위 정밀도, 오탐 가능).
- absence(무활동)와 **보완 관계** — 재실 중 무활동 ≠ 외출.
- 신원은 토큰/바인딩이 운반, 위치·SSID·BSSID·MAC은 **신원을 운반하지 않음**.

---

## 9. 결정 기록 & spec 보정 (✅ 2026-06-21 종결)

**확정된 결정:**
- **옵션 1(앱 BSSID 자가보고 + TTL) 채택** — 재실 등뼈를 앱 자가보고로 둔다(§6). 옵션 2(서버 스캐너)는 seam(§1.1) 덕에 무비용 후속 업그레이드로 보류, 옵션 3은 옵션 2의 진화 종착지.
- **자가보고 식별자 SSID → BSSID(집합) 보정 확정** — SSID 충돌(§5) 해소. `presence_devices.home_bssids` 집합 등록·앱 로컬 매칭. → `svc-gateway.md` 재실 §·`db-schema.md` §2.4에 반영 완료. 옵션 2 채택 시에도 폴백 경로에 유지.
- **홈 BSSID 집합 조립 = A(SSID-그룹 기회적 확장) 확정 (2026-06-21)** — 앱은 한 번에 접속 AP 하나의 BSSID만 보므로 메시/다중 AP 세대에서 집합이 불완전 → false-away 위험(§5 "귀속" 정밀 정정과 별개의 *집합 완전성* 문제). 규칙: 등록 시 현재 BSSID + 그 SSID 저장 → 이후 presence ON·앱 포그라운드에서 **같은 등록 SSID의 새 BSSID 관측 시 자동으로 집합에 추가**(SSID는 보안 식별자 아닌 그룹핑 힌트로만 사용). 공유기 교체(SSID 변경)=재등록. **앱 동작 정본 = `frontend.md §12-2`**(본 문서는 결정 근거). 옵션 2 채택 시 스캐너가 등뼈가 되어 이 조립 로직은 폴백 경로로만 축소.

**후속(옵션 2 채택 시에만):** §7 스캐너 사이드카 윤곽 적용 — `presence_devices`에 `mac` 컬럼 추가, `omnihub-presence-scanner` 컴포넌트, consider_home(~180초) 디바운스. 실배포 어플라이언스 검증 전제(§4.5).

---

## 10. 정본·교차참조
- **확정 스펙(정본)**: `svc-gateway.md` 재실 판정 § · 기기 presence 토큰 § · `DESIGN.md` G2 행 · `db-schema.md` §2.4(`presence_devices`) · `redis-keys.md` §2(`state:home:presence`).
- **본 문서**: 위 스펙의 분석·근거·옵션 레이어(D2 무중복 — 메커니즘은 위가 정본).
- 관련: `auth.md` §2.4(좁은 자격 예외)·§2.5 · `DESIGN.md` §21.1-7(absence/presence) · R26 부근(원격접근 미도입 맥락).
