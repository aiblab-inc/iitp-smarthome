// 커미셔닝 credential → matter.js discovery 계획 산출 (정본 design/svc-matter.md DM2 §1).
//
// 플랫폼별로 OS 가 앱에 넘기는 credential 의 *종류*가 다르다:
//   iOS(MatterSupport)     : 원본 onboarding payload 문자열 → discriminator 를 코드에서 디코드
//   Android(Play Services) : passcode(정수) + IP + port → discriminator 없음, 주소로 직행
//
// index.js 는 모듈레벨 부작용(Redis 연결·controller 기동)이 있어 단위 테스트 대상이 못 되므로,
// 순수 분기 로직만 여기로 분리한다(backfill.js·normalize.js 선례).
import { ManualPairingCodeCodec, QrPairingCodeCodec } from '@matter/main/types';

/** Matter setup passcode 상한 (= 0x5F5E0FE). */
export const MAX_PASSCODE = 99_999_998;

/**
 * @param {object} req  CommissionRequest (proto-loader, oneofs:true → req.credential 에 필드명)
 * @param {{ble?: boolean}} opts  ble = pairing_code 경로의 BLE discovery 허용 여부
 * @returns {{passcode:number, identifierData:object, knownAddress?:{ip:string,port:number}, ble:boolean}}
 */
export function buildCommissionPlan(req, { ble = false } = {}) {
  if (req?.credential === 'on_network') {
    const on       = req.on_network ?? {};
    const passcode = Number(on.passcode);
    const ip       = (on.ip ?? '').trim();
    const port     = Number(on.port);

    if (!Number.isInteger(passcode) || passcode < 1 || passcode > MAX_PASSCODE) {
      throw new Error('INVALID_PASSCODE');
    }

    // zone suffix(fe80::1%30)는 단말 내부 interface index 라 타 호스트에서 재사용 불가.
    // Gateway 가 이미 거절하지만, 새어 들어오면 주소를 버리고 mDNS 폴백으로 간다.
    const usableIp = ip && !ip.includes('%') ? ip : '';

    // mDNS 폴백 식별자 — vid/pid 가 오면 좁히고, 없으면 전체 commissionable({}).
    const vendorId  = Number(on.vendor_id)  || 0;
    const productId = Number(on.product_id) || 0;
    let identifierData = {};
    if (vendorId)       identifierData = productId ? { vendorId, productId } : { vendorId };
    else if (productId) identifierData = { productId };

    return {
      passcode,
      identifierData,
      // ServerAddressIp = {ip, port} — port 없이는 knownAddress 를 구성할 수 없다.
      knownAddress: usableIp && port ? { ip: usableIp, port } : undefined,
      ble: false,  // OS 가 이미 온넷 완료 — network-only discovery
    };
  }

  // iOS 경로 — QR("MT:…")과 11/21자리 매뉴얼 코드를 모두 수용.
  //  - QR   은 full 12-bit discriminator → longDiscriminator
  //  - 매뉴얼 은 4-bit short discriminator → shortDiscriminator
  const code = (req?.pairing_code ?? '').trim();
  if (!code) throw new Error('EMPTY_PAIRING_CODE');

  if (code.startsWith('MT:')) {
    const qr = QrPairingCodeCodec.decode(code)[0];  // QrCodeData[] (다중 페이로드 가능)
    return { passcode: qr.passcode, identifierData: { longDiscriminator: qr.discriminator }, ble };
  }
  const manual = ManualPairingCodeCodec.decode(code);
  return { passcode: manual.passcode, identifierData: { shortDiscriminator: manual.shortDiscriminator }, ble };
}
