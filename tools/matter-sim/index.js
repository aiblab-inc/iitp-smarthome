import http from 'http';

import { Environment, Endpoint, ServerNode } from '@matter/main';
import { ManualPairingCodeCodec, MeasurementType, VendorId } from '@matter/main/types';

import { AirQualitySensorDevice }   from '@matter/main/devices/air-quality-sensor';
import { ContactSensorDevice }      from '@matter/main/devices/contact-sensor';
import { DimmableLightDevice }      from '@matter/main/devices/dimmable-light';
import { DoorLockDevice }           from '@matter/main/devices/door-lock';
import { ColorTemperatureLightDevice } from '@matter/main/devices/color-temperature-light';
import { LaundryWasherDevice }      from '@matter/main/devices/laundry-washer';
import { OccupancySensorDevice }    from '@matter/main/devices/occupancy-sensor';
import { OnOffLightDevice }         from '@matter/main/devices/on-off-light';
import { OnOffPlugInUnitDevice }    from '@matter/main/devices/on-off-plug-in-unit';
import { TemperatureSensorDevice }  from '@matter/main/devices/temperature-sensor';
import { ThermostatDevice }         from '@matter/main/devices/thermostat';
import { WaterValveDevice }         from '@matter/main/devices/water-valve';
import { WindowCoveringDevice }     from '@matter/main/devices/window-covering';

import { ElectricalEnergyMeasurementServer, ElectricalPowerMeasurementServer } from '@matter/main/behaviors';
import { CarbonDioxideConcentrationMeasurementServer } from '@matter/main/behaviors/carbon-dioxide-concentration-measurement';
import { Pm10ConcentrationMeasurementServer }          from '@matter/main/behaviors/pm10-concentration-measurement';
import { Pm25ConcentrationMeasurementServer }          from '@matter/main/behaviors/pm25-concentration-measurement';
import { RelativeHumidityMeasurementServer }           from '@matter/main/behaviors/relative-humidity-measurement';
import { ThermostatServer }                            from '@matter/main/behaviors/thermostat';
import { WindowCoveringServer }                        from '@matter/main/behaviors/window-covering';

import { ElectricalEnergyMeasurement, ElectricalPowerMeasurement } from '@matter/main/clusters';
import { AirQuality }                   from '@matter/main/clusters/air-quality';
import { ConcentrationMeasurement }     from '@matter/main/clusters/concentration-measurement';
import { DoorLock }                     from '@matter/main/clusters/door-lock';
import { ValveConfigurationAndControl } from '@matter/main/clusters/valve-configuration-and-control';

// ─── 환경 설정 ────────────────────────────────────────────────────────────────
const DATA_DIR  = process.env.DATA_DIR  ?? '/tmp/omnihub-sim';
const HTTP_PORT = parseInt(process.env.HTTP_PORT ?? '5600');
const FILTER    = new Set((process.env.MATTER_SIM_SPACES ?? 'all').split(','));

// storage.path는 ServerNode 생성 전에 설정해야 한다
Environment.default.vars.set('storage.path', DATA_DIR);

// ─── 기기 정의 테이블 ─────────────────────────────────────────────────────────
// 거실(4) 안방(4) 주방(2) 현관(3) 욕실(2) = 총 15개
// disc/pass는 고정값 → 재시작 후에도 동일 코드로 commissioning 가능
const DEVICES = [
  { id: 'living-light',    label: '거실등',       space: 'living',   type: 'color-light',     port: 5540, disc: 3840, pass: 20202021 },
  { id: 'living-plug',     label: 'TV콘센트',     space: 'living',   type: 'plug-energy',     port: 5541, disc: 3841, pass: 20202022 },
  { id: 'living-occ',      label: '재실센서',     space: 'living',   type: 'occupancy',       port: 5542, disc: 3842, pass: 20202023 },
  { id: 'living-air',      label: '공기청정기',   space: 'living',   type: 'air-quality',     port: 5543, disc: 3843, pass: 20202024 },
  { id: 'bedroom-light',   label: '안방등',       space: 'bedroom',  type: 'dimmable-light',  port: 5544, disc: 3844, pass: 20202025 },
  { id: 'bedroom-sensor',  label: '온습도센서',   space: 'bedroom',  type: 'temp-humidity',   port: 5545, disc: 3845, pass: 20202026 },
  { id: 'bedroom-ac',      label: '에어컨',       space: 'bedroom',  type: 'thermostat',      port: 5546, disc: 3846, pass: 20202027 },
  { id: 'bedroom-blind',   label: '전동블라인드', space: 'bedroom',  type: 'window-covering', port: 5547, disc: 3847, pass: 20202028 },
  { id: 'kitchen-light',   label: '주방등',       space: 'kitchen',  type: 'onoff-light',     port: 5548, disc: 3848, pass: 20202029 },
  { id: 'kitchen-washer',  label: '세탁기',       space: 'kitchen',  type: 'washer',          port: 5549, disc: 3849, pass: 20202030 },
  { id: 'entrance-lock',   label: '도어락',       space: 'entrance', type: 'door-lock',       port: 5550, disc: 3850, pass: 20202031 },
  { id: 'entrance-light',  label: '현관등',       space: 'entrance', type: 'onoff-light',     port: 5551, disc: 3851, pass: 20202032 },
  { id: 'entrance-motion', label: '모션센서',     space: 'entrance', type: 'contact-sensor',  port: 5552, disc: 3852, pass: 20202033 },
  { id: 'bathroom-leak',   label: '누수센서',     space: 'bathroom', type: 'contact-sensor',  port: 5553, disc: 3853, pass: 20202034 },
  { id: 'bathroom-valve',  label: '급수밸브',     space: 'bathroom', type: 'water-valve',     port: 5554, disc: 3854, pass: 20202035 },
];

// ─── Endpoint 팩토리 ──────────────────────────────────────────────────────────
const MEAS_ACCURACY = {
  measured: true,
  minMeasuredValue: 0,
  maxMeasuredValue: Number.MAX_SAFE_INTEGER,
  accuracyRanges: [{ rangeMin: 0, rangeMax: Number.MAX_SAFE_INTEGER, fixedMax: 1 }],
};

function makeEndpoint(cfg) {
  switch (cfg.type) {
    case 'color-light':
      return new Endpoint(ColorTemperatureLightDevice, {
        id: cfg.id,
        onOff:        { onOff: false },
        levelControl: { currentLevel: 254 },
        colorControl: {
          colorMode: 2,
          colorTemperatureMireds: 250,
          colorTempPhysicalMinMireds: 153,
          colorTempPhysicalMaxMireds: 500,
          coupleColorTempToLevelMinMireds: 153,
        },
      });

    case 'plug-energy': {
      const MeasuredPlug = OnOffPlugInUnitDevice.with(
        ElectricalPowerMeasurementServer.with(ElectricalPowerMeasurement.Feature.AlternatingCurrent),
        ElectricalEnergyMeasurementServer.with(
          ElectricalEnergyMeasurement.Feature.ImportedEnergy,
          ElectricalEnergyMeasurement.Feature.CumulativeEnergy,
        ),
      );
      return new Endpoint(MeasuredPlug, {
        id: cfg.id,
        electricalPowerMeasurement: {
          activePower: 0, activeCurrent: 0, voltage: 220_000, frequency: 60_000,
          powerMode: ElectricalPowerMeasurement.PowerMode.Ac,
          accuracy: [
            { measurementType: MeasurementType.ActivePower,   ...MEAS_ACCURACY },
            { measurementType: MeasurementType.ActiveCurrent, ...MEAS_ACCURACY },
            { measurementType: MeasurementType.Voltage,       ...MEAS_ACCURACY },
            { measurementType: MeasurementType.Frequency,     ...MEAS_ACCURACY },
          ],
          numberOfMeasurementTypes: 4,
        },
        electricalEnergyMeasurement: {
          accuracy: { measurementType: MeasurementType.ElectricalEnergy, ...MEAS_ACCURACY },
        },
      });
    }

    case 'occupancy':
      return new Endpoint(OccupancySensorDevice, {
        id: cfg.id,
        occupancySensing: {
          occupancy: { occupied: false },
          occupancySensorType: 0,                   // PIR
          occupancySensorTypeBitmap: { pir: true },
        },
      });

    case 'air-quality':
      return new Endpoint(
        AirQualitySensorDevice.with(
          Pm25ConcentrationMeasurementServer.with(ConcentrationMeasurement.Feature.NumericMeasurement),
          Pm10ConcentrationMeasurementServer.with(ConcentrationMeasurement.Feature.NumericMeasurement),
          CarbonDioxideConcentrationMeasurementServer.with(ConcentrationMeasurement.Feature.NumericMeasurement),
        ),
        {
          id: cfg.id,
          airQuality: { airQuality: AirQuality.AirQualityEnum.Good },
          pm25ConcentrationMeasurement: {
            measuredValue: 10,
            measurementUnit: ConcentrationMeasurement.MeasurementUnit.Ugm3,
            measurementMedium: ConcentrationMeasurement.MeasurementMedium.Air,
          },
          pm10ConcentrationMeasurement: {
            measuredValue: 20,
            measurementUnit: ConcentrationMeasurement.MeasurementUnit.Ugm3,
            measurementMedium: ConcentrationMeasurement.MeasurementMedium.Air,
          },
          carbonDioxideConcentrationMeasurement: {
            measuredValue: 450,
            measurementUnit: ConcentrationMeasurement.MeasurementUnit.Ppm,
            measurementMedium: ConcentrationMeasurement.MeasurementMedium.Air,
          },
        },
      );

    case 'dimmable-light':
      return new Endpoint(DimmableLightDevice, {
        id: cfg.id,
        onOff:        { onOff: false },
        levelControl: { currentLevel: 254 },
      });

    case 'temp-humidity':
      return new Endpoint(TemperatureSensorDevice.with(RelativeHumidityMeasurementServer), {
        id: cfg.id,
        temperatureMeasurement:      { measuredValue: 2200 }, // 22.00°C (단위: 0.01°C)
        relativeHumidityMeasurement: { measuredValue: 5500 }, // 55.00%  (단위: 0.01%)
      });

    case 'thermostat':
      return new Endpoint(ThermostatDevice.with(ThermostatServer.with('Heating', 'Cooling')), {
        id: cfg.id,
        thermostat: {
          systemMode: 0,                 // Off
          localTemperature: 2400,        // 24.00°C
          occupiedCoolingSetpoint: 2600, // 26°C
          occupiedHeatingSetpoint: 2000, // 20°C
          minHeatSetpointLimit: 1600,
          maxHeatSetpointLimit: 3000,
          minCoolSetpointLimit: 1600,
          maxCoolSetpointLimit: 3200,
          controlSequenceOfOperation: 4, // CoolingAndHeating
        },
      });

    case 'window-covering':
      return new Endpoint(WindowCoveringDevice.with(WindowCoveringServer.with('Lift', 'PositionAwareLift')), {
        id: cfg.id,
        windowCovering: {
          type: 0, // Rollershutter
          currentPositionLiftPercent100ths: 0,
          targetPositionLiftPercent100ths: 0,
          installedOpenLimitLift: 0,
          installedClosedLimitLift: 10000,
          configStatus: {
            operational: true, onlineReserved: false, liftMovementReversed: false,
            liftPositionAware: true, tiltPositionAware: false,
            liftEncoderControlled: false, tiltEncoderControlled: false,
          },
          operationalStatus: { global: 0, lift: 0, tilt: 0 },
          endProductType: 0,
          mode: { motorDirectionReversed: false, calibrationMode: false, maintenanceMode: false, ledFeedback: false },
        },
      });

    case 'onoff-light':
      return new Endpoint(OnOffLightDevice, {
        id: cfg.id,
        onOff: { onOff: false },
      });

    case 'washer':
      return new Endpoint(LaundryWasherDevice, {
        id: cfg.id,
        operationalState: {
          operationalStateList: [
            { operationalStateId: 0 },
            { operationalStateId: 1 },
            { operationalStateId: 2 },
            { operationalStateId: 3 },
          ],
          operationalState: 0, // Stopped
          phaseList:    null,
          currentPhase: null,
          countdownTime: null,
          operationalError: { errorStateId: 0 },
        },
      });

    case 'door-lock':
      return new Endpoint(DoorLockDevice, {
        id: cfg.id,
        doorLock: {
          lockState: DoorLock.LockState.Locked,
          lockType: 0,
          actuatorEnabled: true,
          operatingMode: 0,
          wrongCodeEntryLimit: 5,
          userCodeTemporaryDisableTime: 10,
        },
      });

    case 'contact-sensor':
      return new Endpoint(ContactSensorDevice, {
        id: cfg.id,
        booleanState: { stateValue: true }, // true = 이벤트 없음 (정상)
      });

    case 'water-valve':
      return new Endpoint(WaterValveDevice, {
        id: cfg.id,
        valveConfigurationAndControl: {
          currentState: ValveConfigurationAndControl.ValveState.Closed,
          targetState:  ValveConfigurationAndControl.ValveState.Closed,
        },
      });

    default:
      throw new Error(`Unknown device type: ${cfg.type}`);
  }
}

// ─── 시뮬레이션 타이머 ────────────────────────────────────────────────────────
function setupSimulation(cfg, endpoint) {
  const timers = [];

  if (cfg.type === 'temp-humidity') {
    // 30초마다 온도/습도 소폭 변동
    timers.push(setInterval(async () => {
      const temp = 2200 + Math.round((Math.random() - 0.5) * 200);  // 20~24°C
      const hum  = 5500 + Math.round((Math.random() - 0.5) * 1000); // 50~60%
      await endpoint.set({ temperatureMeasurement:      { measuredValue: temp } }).catch(() => {});
      await endpoint.set({ relativeHumidityMeasurement: { measuredValue: hum  } }).catch(() => {});
    }, 30_000));
  }

  if (cfg.type === 'occupancy') {
    // 45초마다 40% 확률로 재실 상태 전환
    timers.push(setInterval(async () => {
      if (Math.random() < 0.4) {
        const prev = endpoint.state.occupancySensing.occupancy.occupied;
        await endpoint.set({ occupancySensing: { occupancy: { occupied: !prev } } }).catch(() => {});
      }
    }, 45_000));
  }

  if (cfg.type === 'air-quality') {
    // 60초마다 공기질 수치 변동
    timers.push(setInterval(async () => {
      const pm25 = Math.round(5  + Math.random() * 30);
      const pm10 = Math.round(10 + Math.random() * 40);
      const co2  = Math.round(400 + Math.random() * 200);
      const aq = pm25 < 15 ? AirQuality.AirQualityEnum.Good
               : pm25 < 25 ? AirQuality.AirQualityEnum.Fair
                            : AirQuality.AirQualityEnum.Poor;
      await endpoint.set({
        airQuality:                          { airQuality: aq },
        pm25ConcentrationMeasurement:        { measuredValue: pm25 },
        pm10ConcentrationMeasurement:        { measuredValue: pm10 },
        carbonDioxideConcentrationMeasurement: { measuredValue: co2 },
      }).catch(() => {});
    }, 60_000));
  }

  if (cfg.type === 'plug-energy') {
    // 10초마다 소비전력 갱신 (on 상태일 때만)
    timers.push(setInterval(async () => {
      const on    = endpoint.state.onOff?.onOff ?? false;
      const power = on ? Math.round(50 + Math.random() * 200) * 1000 : 0; // 50~250W (mW)
      await endpoint.set({
        electricalPowerMeasurement: {
          activePower:   power,
          activeCurrent: on ? Math.round(power / 220) : 0, // mA
          voltage:       on ? 220_000 : 0,
          frequency:     on ? 60_000  : 0,
        },
      }).catch(() => {});
    }, 10_000));
  }

  if (cfg.type === 'washer') {
    // 60초 후 2분 세탁 사이클 시작, 5분마다 반복
    const runCycle = async () => {
      await endpoint.set({ operationalState: { operationalState: 1, countdownTime: 120 } }).catch(() => {});
      await new Promise(r => setTimeout(r, 120_000));
      await endpoint.set({ operationalState: { operationalState: 0, countdownTime: null } }).catch(() => {});
    };
    const t = setTimeout(() => {
      runCycle();
      timers.push(setInterval(runCycle, 300_000));
    }, 60_000);
    timers.push(t);
  }

  if (cfg.type === 'contact-sensor') {
    // 모션센서: 30초마다 25% 확률로 감지 / 누수센서: 5분마다 5% 확률로 감지
    const interval    = cfg.id === 'entrance-motion' ? 30_000 : 300_000;
    const probability = cfg.id === 'entrance-motion' ? 0.25   : 0.05;
    timers.push(setInterval(async () => {
      if (Math.random() < probability) {
        await endpoint.set({ booleanState: { stateValue: false } }).catch(() => {}); // 이벤트 발생
        setTimeout(async () => {
          await endpoint.set({ booleanState: { stateValue: true } }).catch(() => {}); // 3초 후 복귀
        }, 3_000);
      }
    }, interval));
  }

  return timers;
}

// ─── Main ─────────────────────────────────────────────────────────────────────
const active = FILTER.has('all') ? DEVICES : DEVICES.filter(d => FILTER.has(d.space));
console.log(`OmniHub Matter Simulator — ${active.length}개 기기 시작 (공간: ${[...FILTER].join(', ')})`);
console.log(`Storage: ${DATA_DIR}\n`);

const entries = [];

for (let i = 0; i < active.length; i++) {
  const cfg = active[i];
  const endpoint = makeEndpoint(cfg);

  const server = await ServerNode.create({
    id: cfg.id,
    network:      { port: cfg.port },
    commissioning: { passcode: cfg.pass, discriminator: cfg.disc },
    basicInformation: {
      vendorName:   'OmniHub Sim',
      vendorId:     VendorId(0xFFF1),
      nodeLabel:    cfg.label,
      productName:  cfg.label,
      productLabel: cfg.label,
      productId:    0x8000 + i,
      serialNumber: `omni-sim-${cfg.id}`,
      uniqueId:     cfg.id,
    },
  });

  await server.add(endpoint);
  await server.start();

  const timers = setupSimulation(cfg, endpoint);
  entries.push({ cfg, server, endpoint, timers });

  const code = ManualPairingCodeCodec.encode({ discriminator: cfg.disc, passcode: cfg.pass });
  console.log(`  [${cfg.space.padEnd(8)}] ${cfg.label.padEnd(10)}  port=${cfg.port}  code=${code}`);
}

console.log(`\n모든 기기 준비 완료. GET http://localhost:${HTTP_PORT}/devices 에서 pairing code 확인\n`);

// ─── HTTP 서버 (pairing code 노출) ────────────────────────────────────────────
const httpServer = http.createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/devices') {
    const list = active.map(cfg => ({
      id:           cfg.id,
      label:        cfg.label,
      space:        cfg.space,
      type:         cfg.type,
      port:         cfg.port,
      pairing_code: ManualPairingCodeCodec.encode({ discriminator: cfg.disc, passcode: cfg.pass }),
    }));
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(list, null, 2));
    return;
  }
  if (req.method === 'GET' && req.url === '/health') {
    res.writeHead(200, { 'Content-Type': 'text/plain' });
    res.end(`ok (${entries.length} devices running)`);
    return;
  }
  res.writeHead(404);
  res.end('not found');
});

httpServer.listen(HTTP_PORT);

// ─── Graceful shutdown ────────────────────────────────────────────────────────
async function shutdown(sig) {
  console.log(`\n${sig} 수신, 종료 중...`);
  httpServer.close();
  for (const { timers, server } of entries) {
    timers.forEach(t => clearInterval(t));
    await server.close().catch(() => {});
  }
  process.exit(0);
}

process.once('SIGTERM', () => shutdown('SIGTERM'));
process.once('SIGINT',  () => shutdown('SIGINT'));
