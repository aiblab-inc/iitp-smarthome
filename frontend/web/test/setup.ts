import { afterEach } from 'vitest';
import { cleanup } from '@testing-library/react';

// 각 테스트 후 React 트리 정리(jsdom DOM 누수 방지).
afterEach(() => cleanup());
