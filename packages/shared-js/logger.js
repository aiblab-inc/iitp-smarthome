'use strict';

/**
 * OmniHub 공유 로거 (Node.js / pino).
 * JSON 포맷: ts, level, service, trace.{request_id, correlation_id}, msg
 */
const pino = require('pino');

/**
 * 서비스 이름을 바인딩한 pino 로거를 생성한다.
 * @param {string} service
 * @returns {import('pino').Logger}
 */
function createLogger(service) {
  return pino({
    level: 'info',
    timestamp: () => `,"ts":"${new Date().toISOString()}"`,
    base: { service },
    messageKey: 'msg',
    formatters: {
      level: (label) => ({ level: label.toUpperCase() }),
    },
  });
}

/**
 * trace IDs를 바인딩한 자식 로거를 반환한다.
 * gRPC 핸들러 시작 시 호출하여 이후 로그에 trace 필드를 자동 포함시킨다.
 * @param {import('pino').Logger} logger
 * @param {string} requestId
 * @param {string} correlationId
 * @returns {import('pino').Logger}
 */
function withTrace(logger, requestId, correlationId) {
  return logger.child({
    trace: { request_id: requestId, correlation_id: correlationId },
  });
}

module.exports = { createLogger, withTrace };
