# Matter Hub 실제 물리 기기 연동 계획서 (Actual Integration Plan)

본 문서는 추후 실제 **물리 Matter Controller 및 실물 기기 제어망**을 연동하여 개발을 수행할 때 그대로 대입하여 적용할 기술 스펙 및 구현 계획서입니다.

---

## 1. 1단계: 패키지 의존성 세팅

`services/matter/package.json` 의존성에 `@matter/main` 및 `@matter/node` v0.17.0 공식 NPM 레지스트리 패키지가 전격 추가되었으며, 모노레포 루트 수준에서의 의존성 설치가 이미 에러 없이 완료되었습니다.

- **추가된 주요 의존성**:
  - `@matter/main`: `^0.17.0` (핵심 Matter 스펙 및 클러스터 도메인)
  - `@matter/node`: `^0.17.0` (Node.js 전용 UDS, 네트워킹 및 SQLite 스토리지 드라이버 포함)

---

## 2. 2단계: `matter.js` 자체 SQLite 스토리지 자동화 구성

사용자가 별도의 네이티브 C++ 바인딩 컴파일 모듈을 빌드하지 않아도, `matter.js` 패키지 내부의 `SqliteStorageDriver`가 **Node.js v22+ 런타임의 내장 `sqlite` (`node:sqlite` 모듈)을 자동 탐색**하여 SQLite 스토리지 영속화를 직접 수행합니다.

### 2.1 스토리지 주입 설정 예시
`matter.js` v0.17.0 런타임 기동 시 다음과 같이 `storageDriver`와 `storageDirectory` 설정을 단순 구성하여 `matter.db`를 자체 운영하도록 유도합니다.

```javascript
const config = {
  // SQLite 드라이버 연동 선언 (Node.js v22+ 내장 모듈 우선 탐색)
  storageDriver: "sqlite",
  
  // 지능형 디렉토리 폴백 경로 지정
  storageDirectory: getRuntimeDirectory(),
};
```

### 2.2 지능형 디렉토리 폴백 (Directory Fallback) 헬퍼
일반 권한으로 구동되는 로컬 개발 환경(macOS 등)에서 `/var/run/omnihub` 디렉토리의 쓰기 권한이 없어서 프로세스가 뻗는 현상을 완전히 회피하기 위해, 다음과 같은 디렉토리 동적 점검 코드를 `services/matter/index.js`에 내장하여 적용합니다.

```javascript
const fs = require('fs');
const path = require('path');

function getRuntimeDirectory() {
  const systemDir = '/var/run/omnihub';
  try {
    // Check if the system directory exists and is writable
    if (!fs.existsSync(systemDir)) {
      fs.mkdirSync(systemDir, { recursive: true });
    }
    // Test write permission
    const testFile = path.join(systemDir, '.write_test');
    fs.writeFileSync(testFile, 'test');
    fs.unlinkSync(testFile);
    
    return systemDir;
  } catch (err) {
    // Graceful fallback to tmp directory in local development
    const fallbackDir = '/tmp/omnihub';
    if (!fs.existsSync(fallbackDir)) {
      fs.mkdirSync(fallbackDir, { recursive: true });
    }
    return fallbackDir;
  }
}
```

---

## 3. 3단계: DM7 동적 기기 탐색 및 스키마 무관여 상태 캐싱

`matter.js` 생태계의 무한 확장성을 지원하고 신규 디바이스 추가 시 재배포를 없애기 위해 **동적 메타데이터 주입 패턴 (Metadata-driven Dynamic Integration)**을 이식합니다.

### 3.1 런타임 기기 기능 탐색 (Dynamic Introspection)
페어링(Commissioning) 완료 혹은 기동 리셋 시, Endpoint가 소유한 클러스터 목록과 속성 명세(Attribute Schema)를 하드코딩 없이 런타임에 직접 인터스펙션(Introspection)하여 `CatalogEvent`로 전파합니다.

```javascript
function inspectNode(node) {
  const catalog = {
    node_id: node.id,
    info: {
      vendor_name: node.basicInformation?.vendorName || "Unknown",
      product_name: node.basicInformation?.productName || "Smart Device",
      firmware_version: node.basicInformation?.softwareVersionString || "1.0.0",
      serial_number: node.basicInformation?.serialNumber || "SN-DEFAULT"
    },
    online: true,
    endpoints: []
  };

  // Loop through physical endpoints mapped inside matter.js NodeInstance
  for (const endpoint of node.endpoints) {
    const epDetails = {
      ep: endpoint.id,
      device_type: endpoint.deviceType,
      clusters: []
    };

    for (const cluster of endpoint.clusters) {
      epDetails.clusters.push({
        cl: cluster.id,
        commands: Object.keys(cluster.commands || {}),
        writable_attributes: Object.values(cluster.attributes || {})
          .filter(attr => attr.isWritable)
          .map(attr => ({
            attribute: attr.name,
            type: attr.schema.type, // e.g. "bool", "uint8"
            min: attr.schema.min,
            max: attr.schema.max
          }))
      });
    }
    catalog.endpoints.push(epDetails);
  }
  return catalog;
}
```

### 3.2 스키마 무관여 상태 캐싱 (Agnostic State Caching)
물리 기기의 속성 변화 감지(콜백) 시, 속성 이름을 정적으로 캐싱하지 않고 **`cl:(cluster_id):(attribute_id)`** 규격의 해시 키로 Redis 공유 캐시 `omnihub:device:(node_id):(ep):state`에 원자적으로 적재(`HSET`)합니다.

```javascript
// Example of agnostic state caching upon matter.js callback
async function handleAttributeChanged(nodeId, epId, clusterId, attributeName, newValue) {
  const cacheKey = `omnihub:device:${nodeId}:${epId}:state`;
  const fieldKey = `cl:${clusterId}:${attributeName}`;
  
  // 1. Sync HSET into Redis Shared Memory
  await redis.hset(cacheKey, fieldKey, String(newValue));
  
  // 2. Publish AttributeChangedEvent via Redis Pub/Sub
  const eventPayload = {
    ts: new Date().toISOString(),
    node_id: nodeId,
    ep: epId,
    cl: clusterId,
    attribute: attributeName,
    // Dynamic value mapping based on type
    bool_val: typeof newValue === 'boolean' ? newValue : undefined,
    int32_val: typeof newValue === 'number' && Number.isInteger(newValue) ? newValue : undefined,
    double_val: typeof newValue === 'number' && !Number.isInteger(newValue) ? newValue : undefined
  };
  
  const buffer = AttributeChangedEvent.encode(AttributeChangedEvent.create(eventPayload)).finish();
  await redis.publish('omnihub:event:matter:attribute_changed', buffer);
}
```

---

## 4. 4단계: gRPC 서비스 연동 및 21대 클러스터 지원

`/var/run/omnihub/matter-grpc.sock` UDS 소켓을 개방하는 gRPC Server가 `matter.proto` 규격을 100% 만족하며 동작하도록 인터페이스 핸들러를 바인딩합니다.

### 4.1 gRPC 핸들러와 matter.js 물리 연동 매핑
- `GetNodes`: `ServerNode`에 등록된 활성 노드 풀 목록을 반환합니다.
- `GetNodeState`: 특정 `node_id`의 활성 Endpoints와 Clusters 상세 스펙을 응답합니다.
- `InvokeCommand`: `matter.js` 클러스터 클라이언트 인스턴스를 획득하여 물리 커맨드(`cluster.commands.turnOn()`, `turnOff()` 등)를 비동기 실행하고 5초 이내에 ACK 응답합니다.
- `WriteAttribute`: `cluster.attributes.currentLevel.set(value)` 등의 속성 쓰기 연산을 물리적으로 중계합니다.
- `Commission`: 주입된 `pairing_code`를 기반으로 `ServerNode.commission()` 또는 `Controller.commissionDevice()` 를 가동하여 기기를 탐색하고, 비동기 성공 시 `omnihub:event:matter:commissioning_result`에 결과를 퍼블리시하여 에지 게이트웨이의 `unassigned_new` 알림을 유도합니다.
- `RemoveNode`: `node.decommission()`을 호출하여 기기를 안전하게 제어망에서 퇴출(Remove)합니다.
