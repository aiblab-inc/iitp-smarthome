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

## 후속 project (시드 스택 전제 — home-seed 후)
- `web-admin` / `web-user`: 같은 web 빌드, `storageState`(admin/resident 로그인)만 분기 → `e2e/admin/*`·`e2e/user/*`.
- `wallpad`: baseURL `/wallpad/`(별도 빌드)·client 토큰+PIN 드로어 → `e2e/wallpad/*`.
- `playwright.config.ts` 의 주석 처리된 project 정의를 활성화하고 auth fixture(storageState) 추가하면 된다.
