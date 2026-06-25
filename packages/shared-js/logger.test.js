'use strict';
// LOG_LEVEL env가 pino floor를 제어하는지 검증 (design/logging.md §1). node --test.
const { test } = require('node:test');
const assert = require('node:assert');
const { createLogger, levelFromEnv } = require('./logger');

test('levelFromEnv maps LOG_LEVEL (default/invalid → info)', () => {
  const cases = {
    debug: 'debug', DEBUG: 'debug', info: 'info',
    warn: 'warn', warning: 'warn', // 별칭
    error: 'error', '': 'info', bogus: 'info',
  };
  for (const [val, want] of Object.entries(cases)) {
    process.env.LOG_LEVEL = val;
    assert.strictEqual(levelFromEnv(), want, `LOG_LEVEL=${val}`);
  }
  delete process.env.LOG_LEVEL;
  assert.strictEqual(levelFromEnv(), 'info'); // 미설정
});

test('createLogger respects LOG_LEVEL floor', () => {
  process.env.LOG_LEVEL = 'debug';
  assert.strictEqual(createLogger('x')._pino.level, 'debug');
  process.env.LOG_LEVEL = 'warn';
  assert.strictEqual(createLogger('x')._pino.level, 'warn');
  delete process.env.LOG_LEVEL;
  assert.strictEqual(createLogger('x')._pino.level, 'info');
});
