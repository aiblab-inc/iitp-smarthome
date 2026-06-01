'use strict';

const fs = require('fs');
const path = require('path');
const grpc = require('@grpc/grpc-js');
const protoLoader = require('@grpc/proto-loader');
const Redis = require('ioredis');
const protobuf = require('protobufjs');
const { createLogger, withTrace } = require('omnihub-shared-js');

// 1. Intelligent UDS socket path resolution with local fallback
function getRuntimeDirectory() {
  const systemDir = '/var/run/omnihub';
  try {
    if (!fs.existsSync(systemDir)) {
      fs.mkdirSync(systemDir, { recursive: true });
    }
    // Test write
    const testFile = path.join(systemDir, '.write_test');
    fs.writeFileSync(testFile, 'test');
    fs.unlinkSync(testFile);
    return systemDir;
  } catch (err) {
    const fallbackDir = '/tmp/omnihub';
    if (!fs.existsSync(fallbackDir)) {
      fs.mkdirSync(fallbackDir, { recursive: true });
    }
    return fallbackDir;
  }
}

const RUNTIME_DIR = getRuntimeDirectory();
const SOCKET_PATH = path.join(RUNTIME_DIR, 'matter-grpc.sock');
const REDIS_SOCKET = path.join(RUNTIME_DIR, 'redis.sock');

const log = createLogger('matter');

// 2. Setup Control Network Redis Connection
let redis;
if (fs.existsSync(REDIS_SOCKET)) {
  log.info('Connecting to Control Network Redis via UDS', { socket: REDIS_SOCKET });
  redis = new Redis({ path: REDIS_SOCKET });
} else {
  log.warn('Control Network Redis UDS socket not found, falling back to localhost TCP', { socket: REDIS_SOCKET });
  redis = new Redis({ host: '127.0.0.1', port: 6379 }); // Local dev loopback fallback
}

// 3. Load Protobuf Definitions for Event Serialization
const protoRoot = new protobuf.Root();
protoRoot.resolvePath = (origin, target) => {
  return path.resolve(__dirname, '../../packages/proto', target);
};
const eventsProto = protoRoot.loadSync(path.resolve(__dirname, '../../packages/proto/events.proto'));
const AttributeChangedEvent = eventsProto.lookupType('omnihub.events.AttributeChangedEvent');
const CommissioningResultEvent = eventsProto.lookupType('omnihub.events.CommissioningResultEvent');

// FIFO Transaction Queue for command tracking and correlation (flow-device-event.md §3.1)
// key: node_id:ep:cl:attribute -> value: Array of { transaction_id, caller, timestamp }
const transactionQueue = new Map();

function pushTransaction(nodeId, ep, cl, attribute, caller, transactionId) {
  if (!transactionId) return;
  const queueKey = `${nodeId}:${ep}:${cl}:${attribute}`;
  if (!transactionQueue.has(queueKey)) {
    transactionQueue.set(queueKey, []);
  }
  const txItem = { transaction_id: transactionId, caller, timestamp: Date.now() };
  transactionQueue.get(queueKey).push(txItem);

  // 5 seconds timeout cleanup to prevent memory leaks
  setTimeout(() => {
    const q = transactionQueue.get(queueKey);
    if (q) {
      const idx = q.indexOf(txItem);
      if (idx > -1) {
        q.splice(idx, 1);
        log.info('Transaction item expired and removed', { queueKey, transaction_id: transactionId });
      }
    }
  }, 5000);
}

function popTransaction(nodeId, ep, cl, attribute) {
  const queueKey = `${nodeId}:${ep}:${cl}:${attribute}`;
  const q = transactionQueue.get(queueKey);
  if (q && q.length > 0) {
    return q.shift(); // FIFO Pop
  }
  return null;
}

// 4. Mock 10 Smart Devices conforming to the 21 Matter Cluster Standard & 11 Apartment Spaces (DM3)
const mockDevices = {
  'node-0001': {
    node_id: 'node-0001',
    online: true,
    info: { vendor_name: 'AIBLab Smart Electronics', product_name: 'OmniLight Dimming Bulb', firmware_version: '1.0.5', serial_number: 'SN-LIGHT-0001' },
    endpoints: [
      {
        ep: 1,
        device_type: 256, // On/Off Light
        clusters: [
          { cl: 6, commands: ['on', 'off', 'toggle'], writable_attributes: [{ attribute: 'onOff', type: 'bool' }] },
          { cl: 8, commands: ['moveToLevel'], writable_attributes: [{ attribute: 'currentLevel', type: 'uint8', min: 0, max: 254 }] },
          { cl: 768, commands: ['moveToHue', 'moveToSaturation', 'moveToColorTemperature'], writable_attributes: [
            { attribute: 'currentHue', type: 'uint8', min: 0, max: 254 },
            { attribute: 'colorTemperatureMireds', type: 'uint16', min: 200, max: 500 }
          ]}
        ]
      }
    ],
    state: {
      '1': { '6:onOff': false, '8:currentLevel': 128, '768:currentHue': 0, '768:colorTemperatureMireds': 300 }
    }
  },
  'node-0002': {
    node_id: 'node-0002',
    online: true,
    info: { vendor_name: 'AIBLab Sensors Inc', product_name: 'OmniSensor Multi-Detector', firmware_version: '2.4.0', serial_number: 'SN-SENS-0002' },
    endpoints: [
      {
        ep: 1,
        device_type: 770, // Temperature Sensor
        clusters: [
          { cl: 1026, commands: [], writable_attributes: [] }, // Temperature
          { cl: 1029, commands: [], writable_attributes: [] }, // Humidity
          { cl: 1030, commands: [], writable_attributes: [] }, // Illuminance
          { cl: 1024, commands: [], writable_attributes: [] }  // Occupancy
        ]
      }
    ],
    state: {
      '1': { '1026:measuredValue': 2250, '1029:measuredValue': 4500, '1030:measuredValue': 350, '1024:occupancy': 1 }
    }
  },
  'node-0003': {
    node_id: 'node-0003',
    online: true,
    info: { vendor_name: 'AIBLab Smart Electronics', product_name: 'OmniPlug Eco-Measuring Socket', firmware_version: '3.1.2', serial_number: 'SN-PLUG-0003' },
    endpoints: [
      {
        ep: 1,
        device_type: 266, // Smart Plug
        clusters: [
          { cl: 6, commands: ['on', 'off', 'toggle'], writable_attributes: [{ attribute: 'onOff', type: 'bool' }] },
          { cl: 144, commands: [], writable_attributes: [] } // Electrical Power Measurement
        ]
      }
    ],
    state: {
      '1': { '6:onOff': true, '144:activePower': 45000 } // mW
    }
  },
  'node-0004': {
    node_id: 'node-0004',
    online: true,
    info: { vendor_name: 'AIBLab Appliances', product_name: 'OmniDryer Intelligent Laundry', firmware_version: '1.2.0', serial_number: 'SN-DRYER-0004' },
    endpoints: [
      {
        ep: 1,
        device_type: 112, // Smart Washer/Dryer
        clusters: [
          { cl: 96, commands: ['start', 'stop'], writable_attributes: [] } // Operational State
        ]
      }
    ],
    state: {
      '1': { '96:operationalState': 0, '96:countdownTime': 0 }
    }
  },
  'node-0005': {
    node_id: 'node-0005',
    online: true,
    info: { vendor_name: 'AIBLab Security Systems', product_name: 'OmniGate DoorLock & Valve Control', firmware_version: '4.0.1', serial_number: 'SN-GATE-0005' },
    endpoints: [
      {
        ep: 1,
        device_type: 10, // Smart Lock
        clusters: [
          { cl: 257, commands: ['lock', 'unlock'], writable_attributes: [{ attribute: 'lockState', type: 'uint8' }] }
        ]
      },
      {
        ep: 2,
        device_type: 15, // Valve Configuration
        clusters: [
          { cl: 129, commands: ['open', 'close'], writable_attributes: [{ attribute: 'valveState', type: 'uint8' }] }
        ]
      }
    ],
    state: {
      '1': { '257:lockState': 1 },
      '2': { '129:valveState': 0 }
    }
  },
  'node-0006': {
    node_id: 'node-0006',
    online: true,
    info: { vendor_name: 'AIBLab Smart Electronics', product_name: 'OmniSwitch Dimming Study Light', firmware_version: '1.1.0', serial_number: 'SN-LIGHT-0006' },
    endpoints: [
      {
        ep: 1,
        device_type: 256,
        clusters: [
          { cl: 6, commands: ['on', 'off', 'toggle'], writable_attributes: [{ attribute: 'onOff', type: 'bool' }] },
          { cl: 8, commands: ['moveToLevel'], writable_attributes: [{ attribute: 'currentLevel', type: 'uint8', min: 0, max: 254 }] }
        ]
      }
    ],
    state: {
      '1': { '6:onOff': false, '8:currentLevel': 180 }
    }
  },
  'node-0007': {
    node_id: 'node-0007',
    online: true,
    info: { vendor_name: 'AIBLab Smart Electronics', product_name: 'OmniBalcony Light & Garden Sprinkler', firmware_version: '1.0.1', serial_number: 'SN-GARDEN-0007' },
    endpoints: [
      {
        ep: 1,
        device_type: 256, // Balcony Light
        clusters: [
          { cl: 6, commands: ['on', 'off', 'toggle'], writable_attributes: [{ attribute: 'onOff', type: 'bool' }] }
        ]
      },
      {
        ep: 2,
        device_type: 15, // Balcony Sprinkler Valve
        clusters: [
          { cl: 129, commands: ['open', 'close'], writable_attributes: [{ attribute: 'valveState', type: 'uint8' }] }
        ]
      }
    ],
    state: {
      '1': { '6:onOff': false },
      '2': { '129:valveState': 0 }
    }
  },
  'node-0008': {
    node_id: 'node-0008',
    online: true,
    info: { vendor_name: 'AIBLab Bathroom Tech', product_name: 'OmniBath Fan & Shower Sensor', firmware_version: '2.0.2', serial_number: 'SN-BATH-0008' },
    endpoints: [
      {
        ep: 1,
        device_type: 263, // Fan/Ventilator Switch
        clusters: [
          { cl: 6, commands: ['on', 'off', 'toggle'], writable_attributes: [{ attribute: 'onOff', type: 'bool' }] }
        ]
      },
      {
        ep: 2,
        device_type: 770, // Humidity/Temp Sensor
        clusters: [
          { cl: 1026, commands: [], writable_attributes: [] },
          { cl: 1029, commands: [], writable_attributes: [] }
        ]
      }
    ],
    state: {
      '1': { '6:onOff': false },
      '2': { '1026:measuredValue': 2400, '1029:measuredValue': 5000 } // 24.0 C, 50.00% RH
    }
  },
  'node-0009': {
    node_id: 'node-0009',
    online: true,
    info: { vendor_name: 'AIBLab Kitchen Safety', product_name: 'OmniCook Stove-Sentry & Air Care', firmware_version: '3.0.0', serial_number: 'SN-COOK-0009' },
    endpoints: [
      {
        ep: 1,
        device_type: 266, // Stove Eco-Plug
        clusters: [
          { cl: 6, commands: ['on', 'off', 'toggle'], writable_attributes: [{ attribute: 'onOff', type: 'bool' }] },
          { cl: 144, commands: [], writable_attributes: [] }
        ]
      },
      {
        ep: 2,
        device_type: 771, // Air Quality sensor
        clusters: [
          { cl: 681, commands: [], writable_attributes: [] }, // PM2.5
          { cl: 682, commands: [], writable_attributes: [] }, // PM10
          { cl: 1067, commands: [], writable_attributes: [] } // CO2
        ]
      }
    ],
    state: {
      '1': { '6:onOff': true, '144:activePower': 85000 }, // 85.0W
      '2': { '681:measuredValue': 12, '682:measuredValue': 25, '1067:measuredValue': 650 } // 12ug/m3, 25ug/m3, 650ppm
    }
  },
  'node-0010': {
    node_id: 'node-0010',
    online: true,
    info: { vendor_name: 'AIBLab Window Covers', product_name: 'OmniShade Smart Blind', firmware_version: '1.5.0', serial_number: 'SN-SHADE-0010' },
    endpoints: [
      {
        ep: 1,
        device_type: 514, // Window Covering
        clusters: [
          { cl: 259, commands: ['upOrOpen', 'downOrClose', 'stop'], writable_attributes: [{ attribute: 'currentPositionLiftPercentage', type: 'uint8', min: 0, max: 100 }] }
        ]
      }
    ],
    state: {
      '1': { '259:currentPositionLiftPercentage': 0 } // 0% = Closed, 100% = Open
    }
  }
};

// Seed initial Redis Shared Cache state conforming to cl:cluster_id:attribute_name (DM4)
async function seedRedisCache() {
  try {
    for (const [nodeId, dev] of Object.entries(mockDevices)) {
      for (const [ep, epState] of Object.entries(dev.state)) {
        const cacheKey = `omnihub:device:${nodeId}:${ep}:state`;
        const redisPayload = {};
        for (const [attrKey, val] of Object.entries(epState)) {
          const [cl, attr] = attrKey.split(':');
          redisPayload[`cl:${cl}:${attr}`] = String(val);
        }
        await redis.hset(cacheKey, redisPayload);
      }
    }
    log.info('Successfully seeded all 21-cluster & 10-device mockup registries into Redis Shared Cache');
  } catch (err) {
    log.error('Failed to seed initial Redis cache', { err: err.message });
  }
}
seedRedisCache();

// 5. Periodic Real-Time Device Telemetry Simulator (D15/D16 Engine triggers)
// Fluctuates temperature, humidity, active power, and micro-particles every 10 seconds.
setInterval(async () => {
  try {
    // A. Fluctuate OmniSensor (node-0002) temperature, humidity, lux
    const sens = mockDevices['node-0002'];
    sens.state['1']['1026:measuredValue'] = Math.max(1000, Math.min(3500, Math.round(sens.state['1']['1026:measuredValue'] + (Math.random() - 0.5) * 40)));
    sens.state['1']['1029:measuredValue'] = Math.max(1000, Math.min(9000, Math.round(sens.state['1']['1029:measuredValue'] + (Math.random() - 0.5) * 100)));
    sens.state['1']['1030:measuredValue'] = Math.max(0, Math.min(1000, Math.round(sens.state['1']['1030:measuredValue'] + (Math.random() - 0.5) * 20)));
    
    await publishAttributeChange('node-0002', 1, 1026, 'measuredValue', sens.state['1']['1026:measuredValue']);
    await publishAttributeChange('node-0002', 1, 1029, 'measuredValue', sens.state['1']['1029:measuredValue']);
    await publishAttributeChange('node-0002', 1, 1030, 'measuredValue', sens.state['1']['1030:measuredValue']);

    // B. Fluctuate OmniPlug (node-0003) active power consumption
    const plug = mockDevices['node-0003'];
    if (plug.state['1']['6:onOff']) {
      plug.state['1']['144:activePower'] = Math.max(5000, Math.min(150000, plug.state['1']['144:activePower'] + Math.floor((Math.random() - 0.5) * 5000)));
    } else {
      plug.state['1']['144:activePower'] = 0;
    }
    await publishAttributeChange('node-0003', 1, 144, 'activePower', plug.state['1']['144:activePower']);

    // C. Dryer (node-0004) countdown simulation
    const dryer = mockDevices['node-0004'];
    if (dryer.state['1']['96:operationalState'] === 1) {
      let remaining = dryer.state['1']['96:countdownTime'] - 10;
      if (remaining <= 0) {
        remaining = 0;
        dryer.state['1']['96:operationalState'] = 2; // Completed!
        await publishAttributeChange('node-0004', 1, 96, 'operationalState', 2);
        log.info('Mock Dryer laundry cycle completed! Broadcasting complete event.');
      }
      dryer.state['1']['96:countdownTime'] = remaining;
      await publishAttributeChange('node-0004', 1, 96, 'countdownTime', remaining);
    }

    // D. Bathroom Shower (node-0008) Humidity Simulator (Triggers Auto Ventilation Fan)
    const bath = mockDevices['node-0008'];
    // Slowly fluctuate shower humidity between 40% and 95%
    const humidOffset = (Math.random() - 0.45) * 150; // slightly upward bias
    bath.state['2']['1029:measuredValue'] = Math.max(3000, Math.min(9500, Math.round(bath.state['2']['1029:measuredValue'] + humidOffset)));
    await publishAttributeChange('node-0008', 2, 1029, 'measuredValue', bath.state['2']['1029:measuredValue']);

    // E. 주방 공기질 센서 (node-0009) PM2.5, PM10 & CO2 흔들림
    const cook = mockDevices['node-0009'];
    if (cook.state['1']['6:onOff']) { // If stove is ON, slightly emit pollutants
      cook.state['2']['681:measuredValue'] = Math.max(5, Math.min(120, cook.state['2']['681:measuredValue'] + Math.floor(Math.random() * 5)));
      cook.state['2']['1067:measuredValue'] = Math.max(400, Math.min(2000, cook.state['2']['1067:measuredValue'] + Math.floor(Math.random() * 40)));
    } else { // dissipate pollutants
      cook.state['2']['681:measuredValue'] = Math.max(5, Math.min(120, cook.state['2']['681:measuredValue'] - Math.floor(Math.random() * 3)));
      cook.state['2']['1067:measuredValue'] = Math.max(400, Math.min(2000, cook.state['2']['1067:measuredValue'] - Math.floor(Math.random() * 20)));
    }
    await publishAttributeChange('node-0009', 2, 681, 'measuredValue', cook.state['2']['681:measuredValue']);
    await publishAttributeChange('node-0009', 2, 1067, 'measuredValue', cook.state['2']['1067:measuredValue']);

  } catch (err) {
    log.error('Telemetry simulator loop error', { err: err.message });
  }
}, 10000);

// Helper: atomic cache updater and protobuf pub/sub broadcaster (DM4)
async function publishAttributeChange(nodeId, ep, cl, attribute, value, triggeredBy = 'user', transactionId = '') {
  const cacheKey = `omnihub:device:${nodeId}:${ep}:state`;
  const fieldKey = `cl:${cl}:${attribute}`;
  
  // 1. HSET into Shared Cache Memory (Atomic state mirrored)
  await redis.hset(cacheKey, fieldKey, String(value));

  // 2. Build protobuf serializable payload
  const eventPayload = {
    ts: new Date().toISOString(),
    node_id: nodeId,
    ep: ep,
    cl: cl,
    attribute: attribute,
    triggered_by: triggeredBy,
    transaction_id: transactionId
  };

  if (typeof value === 'boolean') {
    // Encode true/false as int32 (1/0) to avoid protobuf default-value omission for false
    eventPayload.int32_val = value ? 1 : 0;
  } else if (typeof value === 'number') {
    if (Number.isInteger(value)) {
      eventPayload.int32_val = value;
    } else {
      eventPayload.double_val = value;
    }
  } else {
    eventPayload.int32_val = parseInt(value) || 0;
  }

  const errMsg = AttributeChangedEvent.verify(eventPayload);
  if (errMsg) {
    log.error('Protobuf verification error', { err: errMsg });
    throw Error(errMsg);
  }

  const buffer = AttributeChangedEvent.encode(
    AttributeChangedEvent.create(eventPayload)
  ).finish();

  // 3. Publish binary event over Redis control network channel
  await redis.publish('omnihub:event:matter:attribute_changed', buffer);
}

// gRPC Metadata Trace IDs extractor (auth.md §2.1)
function traceLog(call) {
  let requestID = '';
  let correlationID = '';
  if (call.metadata) {
    const reqMetadata = call.metadata.get('x-request-id');
    if (reqMetadata && reqMetadata.length > 0) requestID = reqMetadata[0];
    const corrMetadata = call.metadata.get('x-correlation-id');
    if (corrMetadata && corrMetadata.length > 0) correlationID = corrMetadata[0];
  }
  if (!correlationID) correlationID = requestID;
  return withTrace(log, requestID, correlationID);
}

// 6. gRPC Service Implementation
const packageDefinition = protoLoader.loadSync(
  path.resolve(__dirname, '../../packages/proto/matter.proto'),
  {
    keepCase: true,
    longs: String,
    enums: String,
    defaults: true,
    oneofs: true,
    includeDirs: [path.resolve(__dirname, '../../packages/proto')]
  }
);
const matterProto = grpc.loadPackageDefinition(packageDefinition).omnihub.matter;

const matterServiceHandlers = {
  GetNodes: (call, callback) => {
    const reqLog = traceLog(call);
    reqLog.info('gRPC GetNodes called');
    const nodes = Object.values(mockDevices).map(dev => ({
      node_id: dev.node_id,
      online: dev.online,
      endpoints: dev.endpoints
    }));
    callback(null, { nodes });
  },

  GetNodeState: (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id } = call.request;
    reqLog.info('gRPC GetNodeState called', { node_id });
    const dev = mockDevices[node_id];
    if (!dev) {
      return callback({ code: grpc.status.NOT_FOUND, details: `Node ${node_id} not found` });
    }
    callback(null, { node_id: dev.node_id, online: dev.online, endpoints: dev.endpoints });
  },

  InvokeCommand: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep, cl, command, params, transaction_id } = call.request;
    const txId = transaction_id || '';
    reqLog.info('gRPC InvokeCommand', { node_id, ep, cl, command, transaction_id: txId });

    const callerArr = call.metadata ? call.metadata.get('caller') : [];
    const caller = (callerArr && callerArr.length > 0) ? callerArr[0] : 'user';

    const dev = mockDevices[node_id];
    if (!dev) {
      return callback(null, { ok: false, error: `Node ${node_id} not found` });
    }

    // A. Switch Commands (OnOff)
    if (cl === 6 && (command === 'on' || command === 'off' || command === 'toggle')) {
      let newValue = dev.state[String(ep)]['6:onOff'];
      if (command === 'on') newValue = true;
      else if (command === 'off') newValue = false;
      else if (command === 'toggle') newValue = !newValue;

      dev.state[String(ep)]['6:onOff'] = newValue;

      pushTransaction(node_id, ep, cl, 'onOff', caller, txId);
      const tx = popTransaction(node_id, ep, cl, 'onOff') || { caller: 'user', transaction_id: '' };

      await publishAttributeChange(node_id, ep, cl, 'onOff', newValue, tx.caller, tx.transaction_id);
      reqLog.info('Switch state updated', { node_id, ep, newValue });
      return callback(null, { ok: true });
    }

    // B. Brightness (moveToLevel)
    if (cl === 8 && command === 'moveToLevel' && params) {
      const levelVal = params.fields.level ? params.fields.level.numberValue : 128;
      dev.state[String(ep)]['8:currentLevel'] = levelVal;

      pushTransaction(node_id, ep, cl, 'currentLevel', caller, txId);
      const tx = popTransaction(node_id, ep, cl, 'currentLevel') || { caller: 'user', transaction_id: '' };

      await publishAttributeChange(node_id, ep, cl, 'currentLevel', levelVal, tx.caller, tx.transaction_id);
      return callback(null, { ok: true });
    }

    // C. Dryer cycle start/stop
    if (cl === 96 && ep === 1) {
      if (command === 'start') {
        dev.state['1']['96:operationalState'] = 1; // Running
        dev.state['1']['96:countdownTime'] = 30;    // 30s simulation

        pushTransaction(node_id, ep, cl, 'operationalState', caller, txId);
        const txOp = popTransaction(node_id, ep, cl, 'operationalState') || { caller: 'user', transaction_id: '' };
        await publishAttributeChange(node_id, ep, cl, 'operationalState', 1, txOp.caller, txOp.transaction_id);

        pushTransaction(node_id, ep, cl, 'countdownTime', caller, txId);
        const txCd = popTransaction(node_id, ep, cl, 'countdownTime') || { caller: 'user', transaction_id: '' };
        await publishAttributeChange(node_id, ep, cl, 'countdownTime', 30, txCd.caller, txCd.transaction_id);

        return callback(null, { ok: true });
      } else if (command === 'stop') {
        dev.state['1']['96:operationalState'] = 0; // Stopped
        dev.state['1']['96:countdownTime'] = 0;

        pushTransaction(node_id, ep, cl, 'operationalState', caller, txId);
        const txOp = popTransaction(node_id, ep, cl, 'operationalState') || { caller: 'user', transaction_id: '' };
        await publishAttributeChange(node_id, ep, cl, 'operationalState', 0, txOp.caller, txOp.transaction_id);

        pushTransaction(node_id, ep, cl, 'countdownTime', caller, txId);
        const txCd = popTransaction(node_id, ep, cl, 'countdownTime') || { caller: 'user', transaction_id: '' };
        await publishAttributeChange(node_id, ep, cl, 'countdownTime', 0, txCd.caller, txCd.transaction_id);

        return callback(null, { ok: true });
      }
    }

    // D. DoorLock
    if (cl === 257 && ep === 1 && (command === 'lock' || command === 'unlock')) {
      const lockState = command === 'lock' ? 1 : 2;
      dev.state['1']['257:lockState'] = lockState;

      pushTransaction(node_id, ep, cl, 'lockState', caller, txId);
      const tx = popTransaction(node_id, ep, cl, 'lockState') || { caller: 'user', transaction_id: '' };

      await publishAttributeChange(node_id, ep, cl, 'lockState', lockState, tx.caller, tx.transaction_id);
      return callback(null, { ok: true });
    }

    // E. Valve open/close
    if (cl === 129 && (command === 'open' || command === 'close')) {
      const valveState = command === 'open' ? 1 : 0;
      dev.state[String(ep)]['129:valveState'] = valveState;

      pushTransaction(node_id, ep, cl, 'valveState', caller, txId);
      const tx = popTransaction(node_id, ep, cl, 'valveState') || { caller: 'user', transaction_id: '' };

      await publishAttributeChange(node_id, ep, cl, 'valveState', valveState, tx.caller, tx.transaction_id);
      return callback(null, { ok: true });
    }

    // F. WindowCovering (Blinds)
    if (cl === 259 && (command === 'upOrOpen' || command === 'downOrClose' || command === 'stop')) {
      let liftPercent = dev.state[String(ep)]['259:currentPositionLiftPercentage'];
      if (command === 'upOrOpen') liftPercent = 100;
      else if (command === 'downOrClose') liftPercent = 0;
      
      dev.state[String(ep)]['259:currentPositionLiftPercentage'] = liftPercent;

      pushTransaction(node_id, ep, cl, 'currentPositionLiftPercentage', caller, txId);
      const tx = popTransaction(node_id, ep, cl, 'currentPositionLiftPercentage') || { caller: 'user', transaction_id: '' };

      await publishAttributeChange(node_id, ep, cl, 'currentPositionLiftPercentage', liftPercent, tx.caller, tx.transaction_id);
      return callback(null, { ok: true });
    }

    return callback(null, { ok: false, error: `Command '${command}' not supported/mocked on cluster ${cl}` });
  },

  WriteAttribute: async (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id, ep, cl, attribute, value } = call.request;
    reqLog.info('gRPC WriteAttribute', { node_id, ep, cl, attribute });

    const dev = mockDevices[node_id];
    if (!dev) {
      return callback(null, { ok: false, error: `Node ${node_id} not found` });
    }

    const newValue = call.request[value];
    dev.state[String(ep)][`${cl}:${attribute}`] = newValue;
    await publishAttributeChange(node_id, ep, cl, attribute, newValue);
    
    return callback(null, { ok: true });
  },

  Commission: (call, callback) => {
    const reqLog = traceLog(call);
    const { pairing_code } = call.request;
    reqLog.info('gRPC Commissioning request received', { pairing_code });

    setTimeout(async () => {
      try {
        const newNodeId = 'node-0011'; // Add 11th mock light
        const eventPayload = {
          success: true,
          node_id: newNodeId,
          reason: `Successfully paired mock study light via code ${pairing_code}`
        };

        const catalogJSON = JSON.stringify({
          vendor_name: 'AIBLab Smart Electronics',
          product_name: 'OmniStudy Smart Light',
          firmware_version: '2.0.0',
          serial_number: 'SN-STUDY-0011'
        });
        await redis.hset("omnihub:unassigned_devices", newNodeId, catalogJSON);

        const buffer = CommissioningResultEvent.encode(
          CommissioningResultEvent.create(eventPayload)
        ).finish();
        await redis.publish('omnihub:event:matter:commissioning_result', buffer);
        
        log.info('Mock Commissioning success event & catalog published to Control Network');
      } catch (err) {
        log.error('Mock commissioning callback failed', { err: err.message });
      }
    }, 2000);

    callback(null, { ok: true });
  },

  RemoveNode: (call, callback) => {
    const reqLog = traceLog(call);
    const { node_id } = call.request;
    reqLog.info('gRPC Removing node', { node_id });
    delete mockDevices[node_id];
    callback(null, { ok: true });
  }
};

// 7. Start gRPC Server Over UDS
function startServer() {
  const server = new grpc.Server();
  server.addService(matterProto.MatterService.service, matterServiceHandlers);

  if (fs.existsSync(SOCKET_PATH)) {
    try {
      fs.unlinkSync(SOCKET_PATH);
      log.info('Cleaned up obsolete UDS socket', { socket: SOCKET_PATH });
    } catch (err) {
      log.error('Failed to clean obsolete UDS socket', { socket: SOCKET_PATH, err: err.message });
    }
  }

  const socketDir = path.dirname(SOCKET_PATH);
  if (!fs.existsSync(socketDir)) {
    fs.mkdirSync(socketDir, { recursive: true });
  }

  server.bindAsync(
    `unix:${SOCKET_PATH}`,
    grpc.ServerCredentials.createInsecure(),
    (err) => {
      if (err) {
        log.error('Failed to bind Matter gRPC server to UDS socket', { socket: SOCKET_PATH, err: err.message });
        process.exit(1);
      }
      
      try {
        fs.chmodSync(SOCKET_PATH, 0o770);
        log.info('Set UDS socket file permissions to 0770', { socket: SOCKET_PATH });
      } catch (chmodErr) {
        log.warn('Failed to set UDS socket permissions (0770)', { socket: SOCKET_PATH, err: chmodErr.message });
      }
      
      log.info('Matter Hub Mockup Service running on UDS socket', { socket: SOCKET_PATH });
    }
  );
}

startServer();
