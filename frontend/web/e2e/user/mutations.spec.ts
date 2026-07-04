// web-user mutation E2E — 거주자 쓰기(프로필 이름) + 자동화 규칙 CRUD. ⚠️ 시드 스택·단방향(재시드 권장).
// 읽기 spec(home/profile)보다 알파벳 뒤 → 읽기 먼저. 이름변경은 원복, 규칙은 create→delete 자기정리 → 재실행 가능.
import { test, expect } from '../authedTest'; // 테스트별 API 로그인 세션(RTR 1회용 refresh 쿠키 대응) — authedTest.ts

test.describe('거주자 mutation — 시드 스택·단방향', () => {
  test('프로필 이름 변경 → 토스트 + 영속(재조회) — 원복', async ({ page }) => {
    await page.goto('/profile');
    // 신원 행: 이름 input(placeholder 홍길동) + 변경 버튼. 비밀번호 변경에도 '변경'이 있어 행으로 스코프.
    const nameRow = page.locator('.acct-row').filter({ has: page.getByPlaceholder('홍길동') });
    await expect(nameRow.getByPlaceholder('홍길동')).toHaveValue('엄마'); // 시드 baseline

    await nameRow.getByPlaceholder('홍길동').fill('E2E엄마');
    await nameRow.getByRole('button', { name: '변경' }).click();
    await expect(page.getByText('이름이 변경되었습니다')).toBeVisible();
    // durable: 재진입 → useAuth 가 갱신된 user.name 으로 input 초기화(SDK updateMe 왕복 증거).
    await page.reload();
    await expect(page.locator('.acct-row').filter({ has: page.getByPlaceholder('홍길동') }).getByPlaceholder('홍길동')).toHaveValue('E2E엄마');

    // 원복(멱등) — baseline '엄마' 복구(변경 버튼은 현재값과 다를 때만 활성).
    const row2 = page.locator('.acct-row').filter({ has: page.getByPlaceholder('홍길동') });
    await row2.getByPlaceholder('홍길동').fill('엄마');
    await row2.getByRole('button', { name: '변경' }).click();
    await expect(page.getByText('이름이 변경되었습니다')).toBeVisible();
  });

  test('자동화 규칙 CRUD — 생성 → 목록 반영 → 삭제', async ({ page }) => {
    page.on('dialog', (d) => void d.accept()); // onDelete 의 window.confirm 자동 수락
    await page.goto('/automation');
    await expect(page.getByRole('heading', { name: '자동화' })).toBeVisible();

    const RULE = 'E2E자동화규칙';
    // 생성: control 규칙(기본 트리거 recurring 08:00 = 유효 cron `0 8 * * *`).
    await page.getByRole('button', { name: '+ 규칙 추가' }).click();
    await page.getByPlaceholder(/평일 아침/).fill(RULE);            // 규칙 이름
    await page.getByPlaceholder(/거실 조명을 켜고/).fill('거실 조명 켜줘'); // 동작(자연어)
    await page.getByRole('button', { name: '저장', exact: true }).click();

    // 목록 반영(POST 왕복 증거) — auto-name 텍스트 보유 행.
    const ruleRow = page.locator('.auto-row').filter({ hasText: RULE });
    await expect(ruleRow).toBeVisible();

    // 삭제: 해당 행의 삭제 → confirm 수락 → 행 소멸(durable, 토스트 비의존).
    await ruleRow.getByRole('button', { name: '삭제' }).click();
    await expect(ruleRow).toHaveCount(0, { timeout: 15_000 });
  });

  // 기기 제어 토글 WS 왕복 — onToggle 은 낙관적 갱신(2000ms 내 미확정 시 롤백+에러배너) 후 ws.sendControl.
  // matter-sim 이 device_state 로 확정하면 값 유지, 미확정이면 롤백된다. 따라서 "롤백창 경과 후에도 유지"가
  // WS 왕복(낙관적 단독과 구분)의 증거. 성공 경로엔 토스트 없음(web 은 실패만 인라인 에러) → 에러배너 부재도 단언.
  test('기기 제어 토글 → WS 왕복 확정(낙관적 롤백 없음·에러 없음) — 원복', async ({ page }) => {
    await page.goto('/');
    // 거실(기본 탭) 거실등 = 제어 가능(cl6 OnOff). 카드 내 토글 버튼 텍스트 켜짐/꺼짐.
    const card = page.locator('.dev-card').filter({ hasText: '거실등' });
    await expect(card).toBeVisible();
    const toggle = card.getByRole('button');
    const before = (await toggle.innerText()).trim();      // '켜짐' | '꺼짐'
    const after = before === '켜짐' ? '꺼짐' : '켜짐';

    await toggle.click();
    await expect(toggle).toHaveText(after);                // 낙관적 즉시 반영
    await page.waitForTimeout(2500);                       // 낙관적 롤백창(2000ms) 경과 대기
    await expect(toggle).toHaveText(after);                // 유지 = matter-sim device_state 확정 도착(WS 왕복)
    await expect(page.getByText('응답 없음')).toHaveCount(0); // 성공 경로 = 롤백 에러배너 부재

    // 원복(멱등) — 동일 왕복으로 baseline 복귀.
    await toggle.click();
    await expect(toggle).toHaveText(before);
    await page.waitForTimeout(2500);
    await expect(toggle).toHaveText(before);
  });

  // 2-탭 교차화면 실시간 동기 — WS 왕복의 결정적 증명. 탭 B 는 클릭하지 않으므로 낙관적 갱신이 전혀 없고,
  // 오직 Gateway 의 device_state 브로드캐스트(toggle in A → 전 WS 클라이언트 팬아웃)로만 상태가 변한다.
  test('2-탭 교차화면 동기 — A 토글이 B(무조작)에 WS 브로드캐스트로 반영 — 원복', async ({ page }) => {
    const pageB = await page.context().newPage(); // 같은 context(storageState 공유)·독립 WS 연결
    await page.goto('/');
    await pageB.goto('/');
    const toggleA = page.locator('.dev-card').filter({ hasText: '거실등' }).getByRole('button');
    const toggleB = pageB.locator('.dev-card').filter({ hasText: '거실등' }).getByRole('button');
    await expect(toggleA).toBeVisible();
    await expect(toggleB).toBeVisible();

    // 기준선: 두 탭은 같은 device_state 를 공유 → B 의 현재값 기준.
    const before = (await toggleB.innerText()).trim();
    const after = before === '켜짐' ? '꺼짐' : '켜짐';

    // A 에서만 토글 → B 는 무조작(낙관적 없음) → 변화는 오직 WS device_state 브로드캐스트.
    await toggleA.click();
    await expect(toggleB).toHaveText(after, { timeout: 10_000 }); // ← 교차화면 WS 동기 증거
    await expect(toggleA).toHaveText(after);

    // 원복: A 에서 되돌림 → B 도 브로드캐스트로 복귀.
    await toggleA.click();
    await expect(toggleB).toHaveText(before, { timeout: 10_000 });
    await expect(toggleA).toHaveText(before);

    await pageB.close();
  });

  // 자동화 notify 변형 — 알림 동작(severity/audience/template). create→목록→삭제(자기정리).
  test('자동화 규칙 CRUD — notify 변형(템플릿 알림)', async ({ page }) => {
    page.on('dialog', (d) => void d.accept());
    await page.goto('/automation');
    const RULE = 'E2E알림규칙';
    await page.getByRole('button', { name: '+ 규칙 추가' }).click();
    await page.getByPlaceholder(/평일 아침/).fill(RULE);
    // 동작 유형 → notify(라벨 행으로 스코프 — 모달에 select 여러 개).
    await page.locator('label.pf').filter({ hasText: '동작 유형' }).locator('select').selectOption('notify');
    await page.getByPlaceholder(/현관문이 열렸/).fill('테스트 알림 메시지'); // 메시지 템플릿(severity/audience 기본)
    await page.getByRole('button', { name: '저장', exact: true }).click();

    const ruleRow = page.locator('.auto-row').filter({ hasText: RULE });
    await expect(ruleRow).toBeVisible();
    await ruleRow.getByRole('button', { name: '삭제' }).click();
    await expect(ruleRow).toHaveCount(0, { timeout: 15_000 });
  });

  // 자동화 direct_control 변형 — 정해진 명령 즉시 실행. node-1(거실등 cl6 OnOff)에 invoke on(기본 ep1/cl6/on).
  test('자동화 규칙 CRUD — direct_control 변형(직접 명령)', async ({ page }) => {
    page.on('dialog', (d) => void d.accept());
    await page.goto('/automation');
    const RULE = 'E2E직접제어규칙';
    await page.getByRole('button', { name: '+ 규칙 추가' }).click();
    await page.getByPlaceholder(/평일 아침/).fill(RULE);
    await page.locator('label.pf').filter({ hasText: '동작 유형' }).locator('select').selectOption('direct_control');
    await page.getByPlaceholder('node-id').fill('node-1'); // 거실등 — 기본 op=invoke·ep1·cl6·command=on
    await page.getByRole('button', { name: '저장', exact: true }).click();

    const ruleRow = page.locator('.auto-row').filter({ hasText: RULE });
    await expect(ruleRow).toBeVisible();
    await ruleRow.getByRole('button', { name: '삭제' }).click();
    await expect(ruleRow).toHaveCount(0, { timeout: 15_000 });
  });
});
