import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, act, waitFor } from '@testing-library/react';

// F1(HIGH) — 확장 선택 레이스 가드(selectedRef). A→B 빠른 전환 후 늦게 온 A 상세 응답이
// B 선택 상태의 detail/envForm 을 오염(= A 의 비밀 env 를 B config 로 저장)시키면 안 된다.
// 컴포넌트는 api·WSContext·toast 3개 모듈만 의존 → 전부 vi.mock 으로 스텁하고 deferred 로 응답 순서를 제어한다.

interface Deferred<T> { promise: Promise<T>; resolve: (v: T) => void }
function deferred<T>(): Deferred<T> {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => { resolve = r; });
  return { promise, resolve };
}

const mocks = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  apiPut: vi.fn(),
  apiDelete: vi.fn(),
  push: vi.fn(),
}));

vi.mock('../src/api', () => ({
  apiGet: mocks.apiGet, apiPost: mocks.apiPost, apiPut: mocks.apiPut, apiDelete: mocks.apiDelete,
}));
// onExtensions 는 구독만(라우팅 무관) — no-op unsubscribe 반환. store 는 미사용.
vi.mock('../src/WSContext', () => ({ useWS: () => ({ onExtensions: () => () => {}, store: {} }) }));
vi.mock('../src/components/toast', () => ({ useToasts: () => ({ push: mocks.push }) }));

import { ExtensionsAdmin } from '../src/routes/ExtensionsAdmin';

describe('ExtensionsAdmin 선택 레이스 가드(F1)', () => {
  beforeEach(() => {
    mocks.apiGet.mockReset();
    mocks.push.mockReset();
  });

  it('A→B 전환 후 늦게 도착한 A 상세는 드랍되고 B config 만 표시된다', async () => {
    const list = {
      A: { status: 'validated', config_version: 1 },
      B: { status: 'validated', config_version: 1 },
    };
    const detailA = {
      name: 'A', state: 'validated',
      catalog: { env_schema: { SECRET_A: { label: 'A비밀' } } },
      env_values: { SECRET_A: 'a-secret-value' },
    };
    const detailB = {
      name: 'B', state: 'validated',
      catalog: { env_schema: { KEY_B: { label: 'B키' } } },
      env_values: { KEY_B: 'b-value' },
    };
    const dA = deferred<typeof detailA>();
    const dB = deferred<typeof detailB>();

    mocks.apiGet.mockImplementation((path: string) => {
      if (path === '/api/extensions') return Promise.resolve(list);
      if (path === '/api/extensions/A') return dA.promise;
      if (path === '/api/extensions/B') return dB.promise;
      return Promise.reject(new Error(`unexpected GET ${path}`));
    });

    render(<ExtensionsAdmin />);

    // 목록 렌더 대기(마스터 버튼 A·B)
    const rowA = await screen.findByText('A');
    fireEvent.click(rowA); // select A → loadDetail(A) [pending]
    const rowB = await screen.findByText('B');
    fireEvent.click(rowB); // select B → loadDetail(B) [pending] · selectedRef=B

    // B 응답 먼저 확정 → B config 표시
    await act(async () => { dB.resolve(detailB); });
    await waitFor(() => expect(screen.getByDisplayValue('b-value')).toBeTruthy());

    // A 응답 늦게 도착 → 가드가 드랍(selectedRef=B ≠ A). A 비밀이 폼에 새어들면 안 됨.
    await act(async () => { dA.resolve(detailA); });

    expect(screen.queryByDisplayValue('a-secret-value')).toBeNull();
    expect(screen.getByDisplayValue('b-value')).toBeTruthy();
    // 상세 헤더도 B 유지
    expect(screen.getByRole('heading', { level: 3, name: 'B' })).toBeTruthy();
  });
});
