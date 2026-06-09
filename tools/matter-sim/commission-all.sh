#!/usr/bin/env bash
# OmniHub 가상 Matter 기기 전체 자동 커미셔닝 스크립트
# 사용법:
#   ./commission-all.sh
#   GATEWAY_URL=http://192.168.1.10:8080 SIM_URL=http://192.168.1.20:5600 ./commission-all.sh
set -euo pipefail

GATEWAY_URL="${GATEWAY_URL:-http://localhost:8080}"
SIM_URL="${SIM_URL:-http://localhost:5600}"
DELAY="${COMMISSION_DELAY:-3}"

node --input-type=module - << NODEVARS
const simUrl = '${SIM_URL}';
const gwUrl  = '${GATEWAY_URL}';
const delay  = ${DELAY};

let res;
try {
  res = await fetch(\`\${simUrl}/devices\`);
} catch (e) {
  console.error('시뮬레이터에 연결할 수 없습니다:', simUrl);
  console.error('matter-sim 컨테이너가 실행 중인지 확인하세요.');
  process.exit(1);
}

const devices = await res.json();
console.log(\`\${devices.length}개 기기를 \${gwUrl}에 커미셔닝합니다...\n\`);

for (const dev of devices) {
  const label = \`[\${dev.space.padEnd(8)}] \${dev.label.padEnd(10)} (\${dev.pairing_code})\`;
  process.stdout.write(\`\${label} ... \`);
  try {
    const r = await fetch(\`\${gwUrl}/api/devices/commission\`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ pairing_code: dev.pairing_code }),
    });
    console.log(r.ok ? 'OK' : \`FAIL (\${r.status})\`);
  } catch (e) {
    console.log(\`ERROR: \${e.message}\`);
  }
  await new Promise(r => setTimeout(r, delay * 1000));
}

console.log('\n완료. 커미셔닝 결과는 Redis omnihub:event:matter:commissioning_result 이벤트로 수신됩니다.');
NODEVARS
