// web-user project — 확장 전용 UI(D32, §11-5-ui) 라이브 E2E. ⚠️ 전제: 시드 스택 + kma ext-seed(ui 블록
// 포함 카탈로그, 실 KMA_API_KEY) — kma 가 실황을 실발행하므로 값 단정은 데이터-불가지(라벨·단위·수치형)로
// 검증한다. 라이브 refetch 는 relay 대역(redis 직주입 — kma→relay 경로는 D20 기실증)으로 물리 불가능
// 센티널(-88.8°C)을 쏴 관찰: event:ext:* PSUBSCRIBE → WS ext_state_changed → 단건 refetch(무리로드).
// 센티널 잔존은 다음 정시 발행(HH:10)이 자연 원복한다.
import { execFileSync } from 'node:child_process';
import { test, expect } from '../authedTest';

const REDIS = process.env.E2E_REDIS_CONTAINER ?? 'nextomnihome-omnihub-redis-1';

// 물리 불가능 센티널 — 실황 기온과 절대 충돌하지 않는 refetch 마커
const TEMP_SENTINEL = '-88.8';

function redisCli(...args: string[]) {
  execFileSync('docker', ['exec', REDIS, 'redis-cli', ...args]);
}

// relay PublishState 형상(JSON_PER_FIELD·whole-snapshot REPLACE) — 문자열 필드는 JSON 인용 포함
function injectCurrent(temp: string) {
  redisCli('DEL', 'omnihub:state:ext:kma:current');
  redisCli('HSET', 'omnihub:state:ext:kma:current',
    'temp', temp, 'feelsLikeC', temp, 'humidityPct', '62',
    'precipitationMm', '0', 'wind_mps', '2.5', 'pty_condition', '"맑음"');
  redisCli('PUBLISH', 'omnihub:event:ext:kma:current_updated', '{}');
}

test.describe('확장 전용 UI — kma 날씨 (시드 스택 + kma ext-seed 전제)', () => {
  test('내비 진입점 · 홈 glance 카드 · /ext/kma 풀페이지 렌더', async ({ page }) => {
    await page.goto('/');
    // 내비: running+ui 선언 확장의 동적 진입점(제목 = ui.title.ko)
    await expect(page.getByRole('link', { name: '날씨', exact: true })).toBeVisible();
    // 홈 glance 카드(ui.home_widget stat): 기온·습도 라벨 + 단위 렌더(값은 실황이라 라벨만 단정)
    const glance = page.locator('.ext-glance-card');
    await expect(glance).toBeVisible();
    await expect(glance.getByText('기온')).toBeVisible();
    await expect(glance.getByText('습도')).toBeVisible();
    // 카드 클릭 → /ext/kma 풀페이지: 제목 + page[] stat 위젯(current 슬롯 필드 전개)
    await glance.click();
    await expect(page).toHaveURL(/\/ext\/kma$/);
    await expect(page.getByRole('heading', { name: '날씨' })).toBeVisible();
    await expect(page.getByText('체감')).toBeVisible();
    await expect(page.getByText('강수량')).toBeVisible();
    await expect(page.getByText('풍속')).toBeVisible();
    // stat 값이 실제 수치로 채워졌는지(°C 단위 병기) — 미발행 '—' 가 아니어야 한다(실황 발행 전제)
    const tempStat = page.locator('.extui-stat', { hasText: '기온' }).locator('.extui-stat-value');
    await expect(tempStat).toContainText(/-?\d+(\.\d+)?/);
    await expect(tempStat).toContainText('°C');
    // 예보(text 위젯) — 템플릿 렌더 존재(값은 발행 여부에 따라 수치 또는 — 플레이스홀더, 빈 화면·에러 금지)
    await expect(page.getByText(/1시간 후:/)).toBeVisible();
  });

  test('ext_state_changed 라이브 refetch — redis 이벤트 주입 시 무리로드 갱신', async ({ page }) => {
    await page.goto('/ext/kma');
    // 초기 렌더(수치) 확인 후 센티널 주입 — 화면이 리로드 없이 자동 갱신되어야 한다
    const tempStat = page.locator('.extui-stat', { hasText: '기온' }).locator('.extui-stat-value');
    await expect(tempStat).toContainText(/-?\d+(\.\d+)?/);
    injectCurrent(TEMP_SENTINEL);
    await expect(tempStat).toContainText(TEMP_SENTINEL, { timeout: 10_000 });
    // 홈 glance 카드도 같은 단일 소스(ExtUIContext) — 이동 후 센티널 반영 확인
    await page.goto('/');
    await expect(page.locator('.ext-glance-card').getByText(TEMP_SENTINEL)).toBeVisible();
  });
});
