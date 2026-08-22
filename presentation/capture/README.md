# 발표 화면 캡처 하네스

`presentation/screenshots/*.png` 를 재생성하는 Playwright 스펙. **여기 둔 채로는 실행되지 않는다** —
`playwright.config.ts` 의 `testDir=./e2e` 밖이기 때문이다. 의도된 배치다: `e2e/user/` 에 두면
프로젝트 테스트 실행에 섞이고, 특히 `seed-rules` 는 자동화 규칙을 실제로 생성하는 부작용이 있다.

## 실행

시드 스택(`home-seed` 완료) + LM Studio 기동 전제.

```bash
cp presentation/capture/web-capture.spec.ts       frontend/web/e2e/user/zz-capture.spec.ts
cp presentation/capture/web-chat-capture.spec.ts  frontend/web/e2e/user/zz-chatcap.spec.ts
cp presentation/capture/wallpad-capture.spec.ts   frontend/web/e2e/wallpad/zz-capture.spec.ts
cp presentation/capture/wallpad-grid.spec.ts      frontend/web/e2e/wallpad/zz-grid.spec.ts

cd frontend/web
npx playwright test --project=web-user --grep "발표 캡처"
npx playwright test --project=wallpad  --grep "발표 캡처|월패드 그리드"

rm frontend/web/e2e/user/zz-*.spec.ts frontend/web/e2e/wallpad/zz-*.spec.ts   # 반드시 되돌린다
```

자동화 화면이 비어 있으면 먼저 `seed-rules.spec.ts` 를 같은 방식으로 1회 실행한다(규칙 3건 생성, ~2분).

## 캡처 규칙 두 가지

1. **뷰포트 높이를 콘텐츠에 맞춰 좁힌다.** 1440×900 전체 캡처는 빈 여백이 대부분이라
   슬라이드에서 축소되면 글자가 읽히지 않는다. 축소 배율이 곧 가독성이다.
2. **`deviceScaleFactor: 2`.** 투사 시 선명도를 위해 2배 픽셀 밀도로 찍는다.

## 렌더

```bash
cd presentation
npx @marp-team/marp-cli@latest omnihub-progress-2026.md --pdf --allow-local-files -o omnihub-progress-2026.pdf
```
