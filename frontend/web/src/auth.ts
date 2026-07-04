// 격리된 인증 모듈 — aib-auth Browser SDK(@aiblab/auth-browser-sdk) 단일 진입점.
// 셸/라우트는 SDK 를 직접 만지지 않고 여기서 export 한 authClient·헬퍼만 쓴다(교체 시 1파일).
// 설계 §11-3·§11-7: OAuth(ID/PW)+MFA+패스키, critical 승격(elevate)도 SDK 위임.
import { AuthClient, AuthSetupClient, BrowserLocalStorage } from '@aiblab/auth-browser-sdk';
import { stepUp } from './stepUp';

// pathPrefix='/idp' — Tyk/Vite 가 /idp/* → aib-auth 로 프록시하고 SDK 는 `${pathPrefix}/auth/...` 호출.
// 상대경로라 dev(Vite 프록시)·prod(Tyk 동일 오리진) 공통 — refresh token 은 httpOnly 쿠키(v0.17.0,
// same-origin 이라 SameSite=Lax 로 동작)이고 access token·프로필 캐시만 SDK 가 localStorage 로 관리.
// 부팅 세션 복원은 restoreSession()(AuthContext) — 스토리지로는 쿠키 생사를 알 수 없다.
// onStepUp(§11-1 critical 승격): fetchWithStepUp 이 403 insufficient_scope 가로채면 모달로 자격 수집→SDK elevate.
export const authClient = new AuthClient({
  pathPrefix: '/idp',
  storage: new BrowserLocalStorage(),
  onStepUp: (ctx) => stepUp.request(ctx),
});

// first-run 부트스트랩 전용 클라이언트(설계 §11-12·frontend.md:387) — 최초 관리자 생성은
// authClient(세션 기반)가 아니라 무세션 setup 엔드포인트(`/idp/setup/{status,bootstrap}`)를 쓴다.
// pathPrefix='/idp' → Tyk 가 aib-auth `/setup/*` 로 프록시. 부트스트랩 후 authClient.login 으로 세션 확립.
export const setupClient = new AuthSetupClient('/idp');

// --- JWT scopes (관리 게이팅) — 액세스 토큰의 `scopes` 클레임(CLAUDE.md 인가 규격). UserProfile 엔 미포함이라 토큰을 디코드. ---
function b64urlDecode(seg: string): string {
  let s = seg.replace(/-/g, '+').replace(/_/g, '/');
  const pad = s.length % 4;
  if (pad) s += '='.repeat(4 - pad);
  return atob(s);
}

function decodePayload(token: string | null): Record<string, unknown> | null {
  if (!token) return null;
  try {
    const parts = token.split('.');
    if (parts.length < 2) return null;
    return JSON.parse(b64urlDecode(parts[1]));
  } catch {
    return null;
  }
}

// 토큰 scope 클레임 → 배열. aib-auth 라이브 토큰은 OAuth 표준(RFC 6749 §3.3) `scope`(공백 구분
// 문자열)을 쓴다 — `scopes`(배열) 형태도 방어적으로 함께 지원. 관리 게이팅(hasAdminScope)·승격 배지
// (omnihub:critical 마커, elevation.ts) 공통 소스라 양쪽 형태를 반드시 모두 파싱해야 한다.
export function decodeScopes(token: string | null): string[] {
  const p = decodePayload(token);
  if (!p) return [];
  if (Array.isArray(p.scopes)) return p.scopes as string[];
  if (typeof p.scope === 'string') return p.scope.split(' ').filter(Boolean);
  return [];
}

// JWT exp(만료, epoch 초). 승격 배지 카운트다운 소스(§11-1) — 만료 시각이 곧 승격 창의 종료.
export function decodeExp(token: string | null): number | null {
  const p = decodePayload(token);
  return p && typeof p.exp === 'number' ? p.exp : null;
}

// 관리 라우트(`/admin/*`·상단 `관리▾`) 게이팅: admin:* 또는 admin:<resource> 보유.
export function hasAdminScope(scopes: string[]): boolean {
  return scopes.some((s) => s === 'admin:*' || s.startsWith('admin:'));
}

// 거주자 baseline 게이팅: omnihub:resident 보유(seed auto-grant — 단일세대 등록자 전원). hasAdminScope 와
// 동형(같은 decode 소스라 신뢰성 동일). ⚠️ 결여 시 셸 차단이라 호출측은 fail-open(빈 scopes=디코드 실패
// 의심 시 미차단·서버 403 위임) + admin 예외(세대주 lockout 방지)로 lockout 위험을 줄인다(app.tsx 가드).
export function isResident(scopes: string[]): boolean {
  return scopes.includes('omnihub:resident');
}
