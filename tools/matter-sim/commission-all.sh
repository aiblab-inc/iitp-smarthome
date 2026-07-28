#!/usr/bin/env bash
# OmniHub 가상 Matter 기기 전체 자동 커미셔닝 스크립트
# 커미셔닝은 omnihub:resident 인가가 필요(2026-06-24 MOCK_AUTH 폐지 후) → admin 로그인으로 Bearer 토큰을 선취득한다.
# admin 은 대표거주자 겸용이라 JWT 에 omnihub:resident 포함(D19②/G1) → commission 게이트(resident) 통과.
# ⚠️ 부트스트랩(setup) 완료 후에만 동작 — admin 계정이 있어야 로그인 가능.
# 사용법:
#   ADMIN_EMAIL=admin@omnihub.test ADMIN_PASSWORD='Passw0rd!' ./commission-all.sh
#   ADMIN_EMAIL=... ADMIN_PASSWORD=... GATEWAY_URL=http://192.168.1.10:8080 SIM_URL=http://192.168.1.20:5600 ./commission-all.sh
set -euo pipefail

GATEWAY_URL="${GATEWAY_URL:-http://localhost:8080}"
SIM_URL="${SIM_URL:-http://localhost:5600}"
DELAY="${COMMISSION_DELAY:-3}"
ADMIN_EMAIL="${ADMIN_EMAIL:-}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"

if [[ -z "$ADMIN_EMAIL" || -z "$ADMIN_PASSWORD" ]]; then
  echo "ADMIN_EMAIL / ADMIN_PASSWORD 환경변수가 필요합니다 (setup 으로 만든 대표거주자 계정)." >&2
  echo "예) ADMIN_EMAIL=admin@omnihub.test ADMIN_PASSWORD='Passw0rd!' ./commission-all.sh" >&2
  exit 1
fi

node --input-type=module - << NODEVARS
const simUrl = '${SIM_URL}';
const gwUrl  = '${GATEWAY_URL}';
const delay  = ${DELAY};
const email  = '${ADMIN_EMAIL}';
const pass   = '${ADMIN_PASSWORD}';

// ── admin 로그인 → Bearer 토큰(home-seed P2 동형: POST /idp/auth/login → access_token) ──
let token;
try {
  const lr = await fetch(\`\${gwUrl}/idp/auth/login\`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email, password: pass }),
  });
  if (!lr.ok) {
    console.error(\`로그인 실패 (\${lr.status}) — setup 부트스트랩 완료·자격증명을 확인하세요.\`);
    process.exit(1);
  }
  token = (await lr.json()).access_token;
  if (!token) { console.error('로그인 응답에 access_token 없음'); process.exit(1); }
} catch (e) {
  console.error('aib-auth(/idp) 에 연결할 수 없습니다:', gwUrl, e.message);
  process.exit(1);
}
console.log(\`로그인 OK (\${email}) — Bearer 토큰 취득\n\`);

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
  // Gateway 는 커미셔닝을 한 번에 하나만 허용하고 진행 중이면 409 를 낸다(svc-matter DM2 §1-1).
  // 고정 지연으로는 앞 기기의 완료를 보장할 수 없으므로 409 면 잠금이 풀릴 때까지 재시도한다
  // (matter 내부 타임아웃 60초 + 여유 = 90초 상한).
  const deadline = Date.now() + 90_000;
  for (;;) {
    try {
      const r = await fetch(\`\${gwUrl}/api/devices/commission\`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'Authorization': \`Bearer \${token}\` },
        body: JSON.stringify({ pairing_code: dev.pairing_code }),
      });
      if (r.status === 409 && Date.now() < deadline) {
        process.stdout.write('.');
        await new Promise(res => setTimeout(res, 3000));
        continue;
      }
      console.log(r.ok ? 'OK' : \`FAIL (\${r.status})\`);
    } catch (e) {
      console.log(\`ERROR: \${e.message}\`);
    }
    break;
  }
  await new Promise(r => setTimeout(r, delay * 1000));
}

console.log('\n완료. 커미셔닝 결과는 Redis omnihub:event:matter:commissioning_result 이벤트로 수신됩니다.');
NODEVARS
