// 커미셔닝 credential 분기 단위 테스트 (정본 design/svc-matter.md DM2 §1).
//
// 핵심 회귀 가드:
//  ① Android(on_network) 는 discriminator 없이 knownAddress 로 직행해야 한다 — matter.js 는
//     knownAddress 가 있으면 discovery 를 통째로 건너뛴다(MatterController.commission).
//  ② port 가 없으면 knownAddress 를 만들 수 없다(ServerAddressIp = {ip, port}) → mDNS 폴백.
//  ③ iOS(pairing_code) 경로는 QR/매뉴얼 양쪽 모두 기존 동작을 유지해야 한다(라이브 검증된 경로).
//
// 실행(컨테이너): node --test commission-plan.test.js
import { test } from 'node:test';
import assert from 'node:assert';
import { ManualPairingCodeCodec, QrPairingCodeCodec } from '@matter/main/types';
import { buildCommissionPlan, MAX_PASSCODE } from './commission-plan.js';

const onNetwork = fields => ({ credential: 'on_network', on_network: fields });

test('Android: passcode+ip+port → knownAddress 직행(discriminator 불요)', () => {
  const plan = buildCommissionPlan(onNetwork({ passcode: 20202021, ip: '192.168.1.42', port: 5540 }));
  assert.deepStrictEqual(plan.knownAddress, { ip: '192.168.1.42', port: 5540 });
  assert.strictEqual(plan.passcode, 20202021);
  // OS 가 이미 온넷 완료 — BLE discovery 를 켜면 안 된다(iOS network_only 요구와 동형).
  assert.strictEqual(plan.ble, false);
  // discriminator 를 받지 못하므로 식별자는 비어 있다(= 폴백 시 전체 commissionable).
  assert.deepStrictEqual(plan.identifierData, {});
});

test('Android: vid/pid 는 mDNS 폴백 식별자로 좁힌다', () => {
  const both = buildCommissionPlan(onNetwork({ passcode: 1, ip: '10.0.0.2', port: 5540, vendor_id: 65521, product_id: 32769 }));
  assert.deepStrictEqual(both.identifierData, { vendorId: 65521, productId: 32769 });

  const vidOnly = buildCommissionPlan(onNetwork({ passcode: 1, vendor_id: 65521 }));
  assert.deepStrictEqual(vidOnly.identifierData, { vendorId: 65521 });

  const pidOnly = buildCommissionPlan(onNetwork({ passcode: 1, product_id: 32769 }));
  assert.deepStrictEqual(pidOnly.identifierData, { productId: 32769 });
});

test('Android: port 부재 → knownAddress 미구성(mDNS 폴백)', () => {
  // ServerAddressIp 는 port 필수 — ip 만으로는 주소를 만들 수 없다.
  const plan = buildCommissionPlan(onNetwork({ passcode: 20202021, ip: '192.168.1.42' }));
  assert.strictEqual(plan.knownAddress, undefined);
});

test('Android: IP 전체 부재 → knownAddress 미구성(mDNS 폴백)', () => {
  const plan = buildCommissionPlan(onNetwork({ passcode: 20202021 }));
  assert.strictEqual(plan.knownAddress, undefined);
  assert.strictEqual(plan.passcode, 20202021);
});

test('Android: zone suffix 가 새어 들어오면 주소를 버리고 폴백한다', () => {
  // %30 은 단말 내부 interface index — 타 호스트인 서버에서 재사용하면 잘못된 대상에 붙는다.
  const plan = buildCommissionPlan(onNetwork({ passcode: 20202021, ip: 'fe80::1%30', port: 5540 }));
  assert.strictEqual(plan.knownAddress, undefined);
});

test('Android: passcode 범위 밖은 거절', () => {
  for (const bad of [0, -1, MAX_PASSCODE + 1, 1.5, NaN]) {
    assert.throws(
      () => buildCommissionPlan(onNetwork({ passcode: bad, ip: '10.0.0.2', port: 5540 })),
      /INVALID_PASSCODE/,
      `passcode=${bad} 는 거절되어야 한다`,
    );
  }
  // 경계값은 통과해야 한다.
  assert.strictEqual(buildCommissionPlan(onNetwork({ passcode: 1 })).passcode, 1);
  assert.strictEqual(buildCommissionPlan(onNetwork({ passcode: MAX_PASSCODE })).passcode, MAX_PASSCODE);
});

test('iOS: QR("MT:…") → longDiscriminator (라이브 검증 경로 회귀 가드)', () => {
  // encode 는 페이로드 **배열**을 받는다(다중 페이로드 QR 지원).
  const code = QrPairingCodeCodec.encode([{
    version: 0, vendorId: 65521, productId: 32769, flowType: 0,
    discoveryCapabilities: { onIpNetwork: true }, discriminator: 3840, passcode: 20202021,
  }]);
  const plan = buildCommissionPlan({ credential: 'pairing_code', pairing_code: code }, { ble: true });
  assert.deepStrictEqual(plan.identifierData, { longDiscriminator: 3840 });
  assert.strictEqual(plan.passcode, 20202021);
  assert.strictEqual(plan.ble, true);
  assert.strictEqual(plan.knownAddress, undefined);
});

test('iOS: 매뉴얼 코드 → shortDiscriminator (대시·공백 무관)', () => {
  const code = ManualPairingCodeCodec.encode({ discriminator: 3840, passcode: 20202021 });
  const expected = ManualPairingCodeCodec.decode(code).shortDiscriminator;

  for (const variant of [code, `  ${code}  `]) {
    const plan = buildCommissionPlan({ credential: 'pairing_code', pairing_code: variant }, { ble: false });
    assert.deepStrictEqual(plan.identifierData, { shortDiscriminator: expected });
    assert.strictEqual(plan.passcode, 20202021);
    assert.strictEqual(plan.ble, false);
  }
});

test('iOS: 8자리 setup passcode 를 pairing_code 로 넣으면 거절 (혼동 함정)', () => {
  // 매뉴얼 코드는 11/21자리라 8자리 passcode 는 디코더에서 실패해야 한다 —
  // 이 실패가 Android 경로가 별도 필드군을 강제하는 근거다.
  assert.throws(() => buildCommissionPlan({ credential: 'pairing_code', pairing_code: '20202021' }));
});

test('빈 pairing_code 는 거절', () => {
  for (const bad of [undefined, '', '   ']) {
    assert.throws(
      () => buildCommissionPlan({ credential: 'pairing_code', pairing_code: bad }),
      /EMPTY_PAIRING_CODE/,
    );
  }
});
