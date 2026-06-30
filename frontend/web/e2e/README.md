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
각 admin 테스트가 재로그인 없이 재사용. admin 계정 = `admin@omnihub.test`(home-seed 대표거주자 아빠).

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
resident 계정 = `mom@omnihub.test`(home-seed 엄마, admin:* 없음).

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

## ⚠️ setup vs (web-admin·web-user·wallpad) = 스택 상태가 반대 (절대 동시 실행 금지)
- **setup** project → **클린(미부트스트랩)** 스택. **web-admin·web-user·wallpad** → **시드(configured)** 스택.
- 그래서 `playwright test`(전 project)를 그냥 돌리면 둘 중 하나는 반드시 실패. **항상 `--project` 로 분리 실행**
  (`npm run e2e:setup` / `e2e:admin` / `e2e:user` / `e2e:wallpad`). 바레 `e2e` 스크립트는 의도적으로 제거됨.
- web-admin·web-user·wallpad 는 **같은 시드 스택**을 공유하므로 함께 실행 가능
  (`playwright test --project=web-admin --project=web-user --project=wallpad`).
- CI 2단계 권장: ① 클린 스택 → setup → ② `down -v` 후 시드 스택 → web-admin·web-user·wallpad.

## 후속 project
- (현재 4 project 구현 완료: setup · web-admin · web-user · wallpad.) 추가 시 `playwright.config.ts` 에 project 추가.
