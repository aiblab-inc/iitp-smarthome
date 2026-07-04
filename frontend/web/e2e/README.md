# 웹 E2E (Playwright)

`home-seed`(REST 쌍둥이)가 못 보는 **UI 레벨**(마법사 코드·화면 렌더·WS 구동 갱신)을 실 브라우저로 검증한다.
단일 하네스 + project 분리(설계 §11-7). 현재 구현: **`setup` project**.

## 준비
```bash
npm install                 # 워크스페이스 의존성(@playwright/test 포함)
npx playwright install chromium   # 브라우저 1회 다운로드
```

## setup project — ⚠️ 클린(미부트스트랩) 스택 전제
실제 `/setup` first-run 마법사(부트스트랩→keystone 로그인→세대→평면도→세대원→완료+PIN 안내)를 구동한다.
**부트스트랩은 1회성**이라 이미 구성된(시드된) 스택에선 409 로 실패 → **시드 스택과 공존 불가**.

```bash
# 1) 클린 스택 기동(durable 리셋)
docker compose down -v && docker compose up -d
# 2) setup E2E (web 진입점 = Tyk ingress)
E2E_BASE_URL=http://localhost:8080 npm run e2e:setup    # frontend/web 에서
# 실패 디버깅: npm run e2e:report (trace/screenshot/video = retain-on-failure)
```

- `E2E_BASE_URL` 미지정 시 `http://localhost:8080`(로컬 compose Tyk).
- **setup 은 home-seed 후 실행 금지**(configured 스택). 시드 기반 검증은 후속 project(web-admin/web-user/wallpad).

## web-admin project — ⚠️ 시드(configured) 스택 전제
admin:* 세션으로 `/admin/*` 화면을 **home-seed 데이터**에 대해 검증한다. Playwright auth 패턴:
`auth-admin`(setup 의존)이 실 `/login` 으로 admin 로그인 → `e2e/.auth/admin.json` storageState 저장 →
각 admin 테스트가 재로그인 없이 재사용. admin 계정 = username `dad`(home-seed 대표거주자 아빠, 이메일 dad@omnihub.test 는 연락·복구용 — `admin` 은 aib-auth 예약어라 사용 불가).

```bash
# 1) 시드 스택 — 코어 기동 후 home-seed 1회
docker compose up -d
docker compose --profile seed run --rm home-seed
# 2) web-admin E2E (auth-admin 이 자동 선행 — storageState 생성)
E2E_BASE_URL=http://localhost:8080 npm run e2e:admin
```

## web-user project — ⚠️ 시드(configured) 스택 전제
resident:* 세션으로 **사용자 화면**(홈 2-pane·프로필)을 검증한다. 핵심 = **admin/user 신원 분기**:
거주자는 홈/자동화/프로필만 보고 **'관리' 내비는 노출되지 않아야** 한다(클라 scope 게이팅 불변식).
`auth-user`(의존)가 실 `/login` 으로 resident 로그인 → `e2e/.auth/resident.json` 저장.
resident 계정 = username `mom`(home-seed 엄마, admin:* 없음).

```bash
# 시드 스택(web-admin 과 동일 전제) — docker compose up -d + home-seed 후
E2E_BASE_URL=http://localhost:8080 npm run e2e:user
```

## wallpad project — ⚠️ 시드 스택 + 부트스트랩 네트워크 게이트 전제
월패드 빌드(`/wallpad/` 진입)의 셸·제어 캔버스·chat PIN 드로어를 검증한다. **웹과 달리 로그인 폼이 없다**:
앱이 Gateway 네트워크-게이트에서 client 토큰을 **자동 부트스트랩**(`wallpadAuth.ts` → `/api/wallpad/bootstrap-token`)
하므로 storageState/의존 project 불요. baseURL 만 `/wallpad/` 로 분기.

⚠️ **부트스트랩은 신뢰 네트워크(`WALLPAD_BOOTSTRAP_TRUSTED_CIDR`, dev=127.0.0.0/8 + Tyk XFF) 전제** — 브라우저
요청이 게이트를 통과해야 기기/세대원 데이터가 로드된다. 게이트 미통과 시 헤더만 뜨고 캔버스·드로어 데이터는 빈다.

```bash
# 시드 스택(web-admin/web-user 와 동일 전제) 기동 후
E2E_WALLPAD_URL=http://localhost:8080/wallpad/ npm run e2e:wallpad   # 미지정 시 ${E2E_BASE_URL}/wallpad/
```

월패드 spec: `shell`(헤더·캔버스)·`chat`(PIN 드로어 UI)·`control`(기기 토글 WS 왕복 — 그리드 전환 후 거실등 토글,
device 세션=client 토큰으로 sync+control 허용·PIN 불요. web 과 동일 `DeviceCardView` 선택자·롤백창 경과 후 유지로 WS 왕복 검증)·
`chat-auth`(PIN 위임 전체 흐름 — 이름 선택→PIN `1234`→`/api/wallpad/chat-auth`→OTT→chat WS→active composer. 발화=LLM 의존이라 제외).

## ⚠️ storageState × refresh 쿠키 회전(RTR) — authedTest.ts 경유 필수 (v0.17.0)
refresh token 은 **1회용 httpOnly 쿠키**(재사용 = 403 + 세션 가족 전체 폐기)이고 앱 부팅(restoreSession)이
매번 쿠키를 회전시킨다 → 정적 storageState 파일을 그대로 재사용하면 **둘째 테스트부터 전부 로그아웃 부팅**
(2026-07-04 실증). "테스트 종료 시 회전분 파일 되쓰기" 승계도 회전 직전 쿠키를 캡처하는 경합에서 가족
폐기가 재발해 기각. 채택 = **테스트별 API 로그인**: web-admin·web-user spec 은 `@playwright/test` 대신
**`../authedTest`** 에서 test/expect 를 import 한다 — storageState fixture 가 매 테스트 `/idp/auth/login`
API 로그인으로 **독립 세션(별도 refresh 가족)의 쿠키만** 주입하므로 재사용·순서·병렬 제약이 없다.
신규 authed spec 추가 시 반드시 `../authedTest` 를 쓸 것(wallpad·setup 은 storageState 미사용이라 무관).
auth-admin/auth-user setup project 는 상태 생성용이 아니라 **실 /login UI 커버리지**로 유지.

## ⚠️ setup vs (web-admin·web-user·wallpad) = 스택 상태가 반대 (절대 동시 실행 금지)
- **setup** project → **클린(미부트스트랩)** 스택. **web-admin·web-user·wallpad** → **시드(configured)** 스택.
- 그래서 `playwright test`(전 project)를 그냥 돌리면 둘 중 하나는 반드시 실패. **항상 `--project` 로 분리 실행**
  (`npm run e2e:setup` / `e2e:admin` / `e2e:user` / `e2e:wallpad`). 바레 `e2e` 스크립트는 의도적으로 제거됨.
- web-admin·web-user·wallpad 는 **같은 시드 스택**을 공유하므로 함께 실행 가능
  (`playwright test --project=web-admin --project=web-user --project=wallpad`).
- CI 2단계 권장: ① 클린 스택 → setup → ② `down -v` 후 시드 스택 → web-admin·web-user·wallpad.

## mutation 테스트 (쓰기·critical 승격·자동화 CRUD)
읽기 spec(렌더/prefill, 멱등·무한재실행)과 **분리**해 `admin/mutations.spec.ts`·`user/mutations.spec.ts` 에 둔다
(읽기보다 알파벳 뒤 → 읽기 먼저 실행). 각 테스트는 **원복(이름변경) 또는 자기정리(create→delete)**라 재시드 없이도 재실행 가능.
- **critical 승격(step-up)**: 빈 공간 생성→삭제 시 403→`StepUpModal` 비밀번호(`Passw0rd!`)→elevate→삭제 성공.
  ⚠️ aib-auth 승격 정책(비밀번호→`omnihub:critical`)에 의존 — 비밀번호 수락 후에도 재차 403이면 **테스트 버그 아닌 auth-config 갭**.
- **쓰기+토스트**: 세대 설정 저장 / 프로필 이름 변경 → 토스트 + 재진입 영속 → baseline 원복.
- **자동화 CRUD(3종)**: control(자연어)·notify(템플릿)·direct_control(node-1 invoke on) 각 생성→목록→삭제. (`window.confirm` 은 `page.on('dialog', d=>d.accept())` 로 수락.)
- **기기 제어 토글 WS 왕복**: 거실등 토글 → 낙관적 갱신(2000ms 롤백창) → matter-sim `device_state` 확정.
  **롤백창(2.5s) 경과 후에도 토글 상태 유지** = WS 왕복 도착 증거(낙관적 단독과 구분) + `응답 없음` 에러배너 부재.
  ⚠️ `commissioning_result` 토스트(web 유일 WS→토스트)는 범위 제외 — 실 커미셔닝 유발 필요·flaky.
- **2-탭 교차화면 동기**: 같은 context 두 페이지(독립 WS) → 탭 A 토글이 무조작 탭 B 에 `device_state` 브로드캐스트로만 반영
  (B 는 낙관적 갱신 없음 → WS 왕복·교차클라 실시간 동기의 결정적 증명). `page.context().newPage()` 로 둘째 탭 개설.
- 토스트는 auto-dismiss(3s)라 단언은 **durable outcome**(행 소멸·영속값·토글 상태) 중심으로 작성.

## 후속 project
- (현재 4 project 구현 완료: setup · web-admin · web-user · wallpad.) 추가 시 `playwright.config.ts` 에 project 추가.
