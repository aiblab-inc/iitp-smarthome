'use strict';

/**
 * OmniHub 공유 로거 (Node.js / pino).
 * JSON 포맷: ts, level, service, trace.{request_id, correlation_id}, msg
 *
 * API 규약: **message-first** (`log.info('메시지', { 필드 })`).
 * Go(slog) · Python(structlog) 와 동일한 호출 스타일을 맞춘다.
 * pino 네이티브는 object-first(`info(obj, msg)`)이므로 아래에서 래핑하여
 * 인자 순서를 뒤집어 호출한다. (래핑하지 않으면 두 번째 객체 인자가
 * 메시지 interpolation 값으로 취급되어 구조화 필드가 통째로 드롭된다.)
 */
const pino = require('pino');
const { AsyncLocalStorage } = require('node:async_hooks');

const LEVELS = ['fatal', 'error', 'warn', 'info', 'debug', 'trace'];

/**
 * X5 ambient trace 컨텍스트 (ipc-contracts §8.5).
 * gRPC ingress 가 runWithTrace 로 컨텍스트를 확립하면, 그 비동기 체인 안의 모든 로그가
 * pino mixin 을 통해 trace.{request_id,correlation_id} 를 수동 스레딩 0으로 방출한다.
 */
const traceStore = new AsyncLocalStorage();

/**
 * trace IDs 를 현재 비동기 컨텍스트에 확립하고 fn 을 실행한다(반환값 전달).
 * @param {string} requestId
 * @param {string} correlationId
 * @param {() => any} fn
 */
function runWithTrace(requestId, correlationId, fn) {
  return traceStore.run({ request_id: requestId, correlation_id: correlationId }, fn);
}

/**
 * pino 로거를 message-first 인터페이스로 래핑한다.
 * @param {import('pino').Logger} pinoLogger
 */
function wrap(pinoLogger) {
  const wrapper = { _pino: pinoLogger };
  for (const level of LEVELS) {
    wrapper[level] = (msg, obj) =>
      obj !== undefined ? pinoLogger[level](obj, msg) : pinoLogger[level](msg);
  }
  // trace IDs 등 바인딩용 child — 자식도 동일하게 래핑하여 반환한다.
  wrapper.child = (bindings) => wrap(pinoLogger.child(bindings));
  return wrapper;
}

/**
 * 서비스 이름을 바인딩한 로거를 생성한다.
 * @param {string} service
 */
// levelFromEnv resolves the pino floor from LOG_LEVEL (design/logging.md §1).
// Accepted (case-insensitive): debug/info/warn(=warning)/error. Unset or unrecognized → info.
function levelFromEnv() {
  switch (String(process.env.LOG_LEVEL || '').trim().toLowerCase()) {
    case 'debug': return 'debug';
    case 'warn':
    case 'warning': return 'warn';
    case 'error': return 'error';
    default: return 'info'; // 'info', 미설정, 미인식
  }
}

function createLogger(service) {
  return wrap(
    pino({
      level: levelFromEnv(),
      timestamp: () => `,"ts":"${new Date().toISOString()}"`,
      base: { service },
      messageKey: 'msg',
      // ambient mixin: runWithTrace 스코프 안이면 매 로그에 trace 자동 주입(밖이면 없음).
      mixin() {
        const s = traceStore.getStore();
        return s ? { trace: s } : {};
      },
      formatters: {
        level: (label) => ({ level: label.toUpperCase() }),
      },
    }),
  );
}

/**
 * trace IDs를 바인딩한 자식 로거를 반환한다.
 * gRPC 핸들러 시작 시 호출하여 이후 로그에 trace 필드를 자동 포함시킨다.
 * @param {ReturnType<typeof createLogger>} logger
 * @param {string} requestId
 * @param {string} correlationId
 */
function withTrace(logger, requestId, correlationId) {
  return logger.child({
    trace: { request_id: requestId, correlation_id: correlationId },
  });
}

module.exports = { createLogger, withTrace, runWithTrace, levelFromEnv };
