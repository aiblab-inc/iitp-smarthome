// L1 — 콜드스타트 attr 백필+publish (DESIGN D27 L1).
//
// omnihub-redis 는 ephemeral(volume 없음) → 재시작 시 state:device:attr 의 cl:* 값이 유실된다.
// matter 가 살아있는 채로 redis 만 재시작되면 기존 구독은 재프라이밍되지 않아(이미 established)
// 값이 영영 비고, 그 결과 agent self-heal 이 clusters={} → control 게이트 조용한 실패 + 프론트
// 라이브 상태표시(WS device_state) 공백. reMirrorOwnedState(redis 재연결) 시 노드별로 본 함수를
// 호출해 기기에서 값을 능동 read → canonical publishAttributeChange 로 HSET+발행하면 멤버십·값·
// 프론트 표시가 일괄 복구된다. agent 는 backfill 이벤트를 상태 갱신에만 쓰고 자동화 평가에서
// 제외한다(triggered_by='backfill' 가드) → 콜드스타트 오발화 방지.
//
// 의존성 주입(테스트 가능 단위): index.js 가 redis·publishAttributeChange·availabilityOf·log 주입.
// activeReadNode 의 no-publish 계약은 건드리지 않는다 — 본 함수는 별도 read 루프로
// publishAttributeChange 를 경유(typed oneof 보존: redis 문자열 역직렬화 시 타입 손실 회피).

/**
 * 콜드스타트 감지 시에만 노드 attr 값을 능동 read 하여 HSET+publish.
 *
 * 가드:
 *  - ⓑ 콜드스타트에만: ep 의 redis attr 에 이미 `cl:*` 필드가 있으면(평시 재연결·blip) skip
 *    → 기기 I/O·attribute_changed 폭주 차단.
 *  - ⓒ sleeping/ICD skip: availability==='sleeping' 노드는 force-read 안 함(last-known 유지).
 *
 * @param {{redis:object, publishAttributeChange:Function, availabilityOf:Function, log?:object}} deps
 * @param {{getDevices:Function}} node - matter.js PairedNode
 * @param {string} nodeId - omnihub node id (예: "node-1")
 * @returns {Promise<{backfilled:number, skipped:number, sleeping?:boolean}>}
 */
import { normalizeAttrValue } from './normalize.js';

export async function backfillColdStartState(deps, node, nodeId) {
  const { redis, publishAttributeChange, availabilityOf, log } = deps;

  // ⓒ sleeping/ICD: 도달 불가 → 백필 안 함(GetNodeState 의 avail!=='sleeping' 가드와 정합).
  if (availabilityOf(node, nodeId) === 'sleeping') {
    return { backfilled: 0, skipped: 0, sleeping: true };
  }

  let backfilled = 0;
  let skipped = 0;

  for (const device of node.getDevices()) {
    const ep = device.number;
    // 루트 엔드포인트(ep0) skip — 앱 기기가 아니며(reg·agent 는 ep≥1 만 소비), 접속 직후
    // getDevices() 가 root 를 포함해 node-X:0 인덱스 오염이 실측됨(2026-07-06).
    if (ep === 0) continue;
    const stateKey = `omnihub:state:device:attr:${nodeId}:${ep}`;

    // ⓑ 콜드스타트 감지: cl:* 필드 부재일 때만. availability 만 있는 상태 = 값 유실(콜드스타트).
    const fields = await redis.hkeys(stateKey);
    if (fields.some((f) => f.startsWith('cl:'))) {
      skipped += 1;
      continue;
    }

    for (const cc of device.getAllClusterClients()) {
      const cl = cc.id ?? 0;
      const attrs = cc.attributes ?? {};
      for (const attrName of Object.keys(attrs)) {
        const ac = attrs[attrName];
        if (typeof ac?.get !== 'function') continue;
        try {
          // M3(D30): 정규화 후 스칼라면 발행 — 알려진 struct(occupancy 등)도 의미 스칼라로 포섭.
          // publishAttributeChange 도 진입점에서 재정규화하지만(정규화는 멱등) 스칼라 판정은 여기서.
          const v = normalizeAttrValue(cl, attrName, await ac.get(true)); // requestFromRemote=true → 강제 원격 read
          if (typeof v === 'boolean' || typeof v === 'number' || typeof v === 'string') {
            await publishAttributeChange(nodeId, ep, cl, attrName, v, 'backfill');
            backfilled += 1;
          }
        } catch {
          /* 미가독 attribute skip */
        }
      }
    }
  }

  if (backfilled) {
    log?.info?.('cold-start attr backfill+publish complete', { nodeId, backfilled, skipped });
  }
  return { backfilled, skipped };
}
