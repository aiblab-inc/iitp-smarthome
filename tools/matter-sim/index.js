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
import { AirQualityServer }                            from '@matter/main/behaviors/air-quality';
import { CarbonDioxideConcentrationMeasurementServer } from '@matter/main/behaviors/carbon-dioxide-concentration-measurement';
import { ColorControlServer }                          from '@matter/main/behaviors/color-control';
import { DoorLockServer }                              from '@matter/main/behaviors/door-lock';
import { LevelControlServer }                          from '@matter/main/behaviors/level-control';
import { OccupancySensingServer }                      from '@matter/main/behaviors/occupancy-sensing';
import { OnOffServer }                                 from '@matter/main/behaviors/on-off';
import { Pm10ConcentrationMeasurementServer }          from '@matter/main/behaviors/pm10-concentration-measurement';
import { Pm25ConcentrationMeasurementServer }          from '@matter/main/behaviors/pm25-concentration-measurement';
import { RelativeHumidityMeasurementServer }           from '@matter/main/behaviors/relative-humidity-measurement';
import { ThermostatServer }                            from '@matter/main/behaviors/thermostat';
import { ValveConfigurationAndControlServer }          from '@matter/main/behaviors/valve-configuration-and-control';
import { WindowCoveringServer }                        from '@matter/main/behaviors/window-covering';

import { ElectricalEnergyMeasurement, ElectricalPowerMeasurement } from '@matter/main/clusters';
import { AirQuality }                   from '@matter/main/clusters/air-quality';
import { OccupancySensing }             from '@matter/main/clusters/occupancy-sensing';
import { ConcentrationMeasurement }     from '@matter/main/clusters/concentration-measurement';
import { DoorLock }                     from '@matter/main/clusters/door-lock';
import { ValveConfigurationAndControl } from '@matter/main/clusters/valve-configuration-and-control';

// ─── 전역 예외 방어 ───────────────────────────────────────────────────────────
// 시뮬레이터는 15개 ServerNode 를 한 프로세스에서 돌린다. 특정 기기의 커미셔닝
// (PASE 등) 중 matter.js 가 타이머 콜백에서 던지는 동기 오류(MatterFlowError 등)는
// try/catch 로 잡을 수 없어 프로세스 전체를 죽인다 → 나머지 기기까지 전부 다운.
// 개별 오류는 로깅만 하고 프로세스는 유지하여 다른 기기 서비스가 끊기지 않게 한다.
process.on('uncaughtException',  (err)    => console.error(`[uncaughtException] ${err?.stack ?? err}`));
process.on('unhandledRejection', (reason) => console.error(`[unhandledRejection] ${reason?.stack ?? reason}`));

// ─── 환경 설정 ────────────────────────────────────────────────────────────────
const DATA_DIR  = process.env.DATA_DIR  ?? '/tmp/omnihub-sim';
const HTTP_PORT = parseInt(process.env.HTTP_PORT ?? '5600');
const FILTER    = new Set((process.env.MATTER_SIM_SPACES ?? 'all').split(','));

// storage.path는 ServerNode 생성 전에 설정해야 한다
Environment.default.vars.set('storage.path', DATA_DIR);

// ─── 기기 정의 테이블 ─────────────────────────────────────────────────────────
// 거실(4) 안방(4) 주방(2) 현관(3) 욕실(2) = 총 15개
// disc/pass는 고정값 → 재시작 후에도 동일 코드로 commissioning 가능.
// ★ disc 는 상위 4비트(short discriminator = disc>>8)가 기기마다 유일해야 한다.
//   Manual pairing code 는 short discriminator(4비트)만 담으므로, 상위 니블이
//   겹치면 commissioner 가 한 코드로 여러 기기를 발견해 PASE 가 충돌한다.
//   따라서 disc = (i+1)<<8 로 두어 short = 1..15 가 전부 다르게 한다.
const DEVICES = [
  { id: 'living-light',    label: '거실등',       space: 'living',   type: 'color-light',     port: 5540, disc: 0x100, pass: 20202021 },
  { id: 'living-plug',     label: 'TV콘센트',     space: 'living',   type: 'plug-energy',     port: 5541, disc: 0x200, pass: 20202022 },
  { id: 'living-occ',      label: '재실센서',     space: 'living',   type: 'occupancy',       port: 5542, disc: 0x300, pass: 20202023 },
  { id: 'living-air',      label: '공기청정기',   space: 'living',   type: 'air-quality',     port: 5543, disc: 0x400, pass: 20202024 },
  { id: 'bedroom-light',   label: '안방등',       space: 'bedroom',  type: 'dimmable-light',  port: 5544, disc: 0x500, pass: 20202025 },
  { id: 'bedroom-sensor',  label: '온습도센서',   space: 'bedroom',  type: 'temp-humidity',   port: 5545, disc: 0x600, pass: 20202026 },
  { id: 'bedroom-ac',      label: '에어컨',       space: 'bedroom',  type: 'thermostat',      port: 5546, disc: 0x700, pass: 20202027 },
  { id: 'bedroom-blind',   label: '전동블라인드', space: 'bedroom',  type: 'window-covering', port: 5547, disc: 0x800, pass: 20202028 },
  { id: 'kitchen-light',   label: '주방등',       space: 'kitchen',  type: 'onoff-light',     port: 5548, disc: 0x900, pass: 20202029 },
  { id: 'kitchen-washer',  label: '세탁기',       space: 'kitchen',  type: 'washer',          port: 5549, disc: 0xA00, pass: 20202030 },
  { id: 'entrance-lock',   label: '도어락',       space: 'entrance', type: 'door-lock',       port: 5550, disc: 0xB00, pass: 20202031 },
  { id: 'entrance-light',  label: '현관등',       space: 'entrance', type: 'onoff-light',     port: 5551, disc: 0xC00, pass: 20202032 },
  { id: 'entrance-motion', label: '모션센서',     space: 'entrance', type: 'contact-sensor',  port: 5552, disc: 0xD00, pass: 20202033 },
  { id: 'bathroom-leak',   label: '누수센서',     space: 'bathroom', type: 'contact-sensor',  port: 5553, disc: 0xE00, pass: 20202034 },
  { id: 'bathroom-valve',  label: '급수밸브',     space: 'bathroom', type: 'water-valve',     port: 5554, disc: 0xF00, pass: 20202035 },
];

// ─── 로그 헬퍼 ────────────────────────────────────────────────────────────────
const LABEL = Object.fromEntries(DEVICES.map(d => [d.id, `[${d.space}/${d.label}]`]));

function simLog(tag, msg) {
  const ts = new Date().toISOString().slice(11, 23);
  console.log(`${ts} ${tag.padEnd(18)} ${msg}`);
}

// ─── 로깅 Behavior 팩토리 ─────────────────────────────────────────────────────
function loggingOnOffLight(tag) {
  return class extends OnOffServer.with('Lighting') {
    async on()     { simLog(tag, 'CMD OnOff → ON');     return super.on(); }
    async off()    { simLog(tag, 'CMD OnOff → OFF');    return super.off(); }
    async toggle() { simLog(tag, 'CMD OnOff → TOGGLE'); return super.toggle(); }
  };
}

function loggingOnOff(tag) {
  return class extends OnOffServer {
    async on()     { simLog(tag, 'CMD OnOff → ON');     return super.on(); }
    async off()    { simLog(tag, 'CMD OnOff → OFF');    return super.off(); }
    async toggle() { simLog(tag, 'CMD OnOff → TOGGLE'); return super.toggle(); }
  };
}

function loggingLevel(tag) {
  return class extends LevelControlServer.with('OnOff', 'Lighting') {
    async moveToLevel(req)          { simLog(tag, `CMD Level → ${req.level}`);         return super.moveToLevel(req); }
    async moveToLevelWithOnOff(req) { simLog(tag, `CMD Level(onoff) → ${req.level}`);  return super.moveToLevelWithOnOff(req); }
  };
}

function loggingColorTemp(tag) {
  return class extends ColorControlServer.with('ColorTemperature') {
    async moveToColorTemperature(req) {
      simLog(tag, `CMD ColorTemp → ${req.colorTemperatureMireds} mireds`);
      return super.moveToColorTemperature(req);
    }
  };
}

function loggingThermostat(tag) {
  return class extends ThermostatServer.with('Heating', 'Cooling') {
    async setpointRaiseLower(req) {
      simLog(tag, `CMD Setpoint mode=${req.mode} amount=${req.amount}`);
      return super.setpointRaiseLower(req);
    }
  };
}

function loggingWindowCovering(tag) {
  return class extends WindowCoveringServer.with('Lift', 'PositionAwareLift') {
    async upOrOpen()              { simLog(tag, 'CMD Covering → OPEN');                                  return super.upOrOpen(); }
    async downOrClose()           { simLog(tag, 'CMD Covering → CLOSE');                                 return super.downOrClose(); }
    async stopMotion()            { simLog(tag, 'CMD Covering → STOP');                                  return super.stopMotion(); }
    async goToLiftPercentage(req) { simLog(tag, `CMD Covering → ${req.liftPercent100thsValue / 100}%`); return super.goToLiftPercentage(req); }
  };
}

function loggingDoorLock(tag) {
  return class extends DoorLockServer {
    async lockDoor(req)   { simLog(tag, 'CMD DoorLock → LOCK');   return super.lockDoor(req); }
    async unlockDoor(req) { simLog(tag, 'CMD DoorLock → UNLOCK'); return super.unlockDoor(req); }
  };
}

function loggingValve(tag) {
  return class extends ValveConfigurationAndControlServer {
    // matter.js 기본 ValveConfigurationAndControlServer 는 open/close 를 unimplemented(throw
    // → Matter Failure(0x1))로 둔다. 시뮬레이터가 상태 전이를 직접 구현한다 — currentState/
    // targetState 를 갱신하면 attributeChanged 가 발행돼 다운스트림(matter→Redis state)에 반영된다.
    // (super.open/close 호출 금지: NotImplementedError.)
    async open() {
      simLog(tag, 'CMD Valve → OPEN');
      this.state.targetState  = ValveConfigurationAndControl.ValveState.Open;
      this.state.currentState = ValveConfigurationAndControl.ValveState.Open;
    }
    async close() {
      simLog(tag, 'CMD Valve → CLOSE');
      this.state.targetState  = ValveConfigurationAndControl.ValveState.Closed;
      this.state.currentState = ValveConfigurationAndControl.ValveState.Closed;
    }
  };
}

// ─── Endpoint 팩토리 ──────────────────────────────────────────────────────────
const MEAS_ACCURACY = {
  measured: true,
  minMeasuredValue: 0,
  maxMeasuredValue: Number.MAX_SAFE_INTEGER,
  accuracyRanges: [{ rangeMin: 0, rangeMax: Number.MAX_SAFE_INTEGER, fixedMax: 1 }],
};

function makeEndpoint(cfg) {
  const tag = LABEL[cfg.id];
  switch (cfg.type) {
    case 'color-light':
      return new Endpoint(ColorTemperatureLightDevice.with(
        loggingOnOffLight(tag), loggingLevel(tag), loggingColorTemp(tag),
      ), {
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
        loggingOnOff(tag),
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
      // OccupancySensing rev5+ 는 감지 타입 feature 선언을 요구한다(미선언 시 에러).
      // 본 sim 은 PIR 센서이므로 PassiveInfrared feature 선언.
      return new Endpoint(
        OccupancySensorDevice.with(OccupancySensingServer.with(OccupancySensing.Feature.PassiveInfrared)),
        {
          id: cfg.id,
          occupancySensing: {
            occupancy: { occupied: false },
            occupancySensorType: 0,                   // PIR
            occupancySensorTypeBitmap: { pir: true },
          },
        },
      );

    case 'air-quality':
      return new Endpoint(
        AirQualitySensorDevice.with(
          // AirQualityEnum 의 Fair/Moderate/VeryPoor/ExtremelyPoor 값은 해당 feature 선언이
          // 있어야 conformance 허용됨(Good/Poor 은 baseline). 미선언 시 set 이 rollback 됨.
          AirQualityServer.with(
            AirQuality.Feature.Fair,
            AirQuality.Feature.Moderate,
            AirQuality.Feature.VeryPoor,
            AirQuality.Feature.ExtremelyPoor,
          ),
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
      return new Endpoint(DimmableLightDevice.with(loggingOnOffLight(tag), loggingLevel(tag)), {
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
      return new Endpoint(ThermostatDevice.with(loggingThermostat(tag)), {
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
      return new Endpoint(WindowCoveringDevice.with(loggingWindowCovering(tag)), {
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
      return new Endpoint(OnOffLightDevice.with(loggingOnOffLight(tag)), {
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
      return new Endpoint(DoorLockDevice.with(loggingDoorLock(tag)), {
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
      return new Endpoint(WaterValveDevice.with(loggingValve(tag)), {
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
  const tag = LABEL[cfg.id];

  if (cfg.type === 'temp-humidity') {
    timers.push(setInterval(async () => {
      const temp = 2200 + Math.round((Math.random() - 0.5) * 200);
      const hum  = 5500 + Math.round((Math.random() - 0.5) * 1000);
      await endpoint.set({ temperatureMeasurement:      { measuredValue: temp } }).catch(() => {});
      await endpoint.set({ relativeHumidityMeasurement: { measuredValue: hum  } }).catch(() => {});
      simLog(tag, `SIM 온도=${(temp/100).toFixed(1)}°C 습도=${(hum/100).toFixed(1)}%`);
    }, 30_000));
  }

  if (cfg.type === 'occupancy') {
    timers.push(setInterval(async () => {
      if (Math.random() < 0.4) {
        const prev = endpoint.state.occupancySensing.occupancy.occupied;
        await endpoint.set({ occupancySensing: { occupancy: { occupied: !prev } } }).catch(() => {});
        simLog(tag, `SIM 재실=${!prev ? '감지' : '없음'}`);
      }
    }, 45_000));
  }

  if (cfg.type === 'air-quality') {
    timers.push(setInterval(async () => {
      const pm25 = Math.round(5  + Math.random() * 30);
      const pm10 = Math.round(10 + Math.random() * 40);
      const co2  = Math.round(400 + Math.random() * 200);
      const aq = pm25 < 15 ? AirQuality.AirQualityEnum.Good
               : pm25 < 25 ? AirQuality.AirQualityEnum.Fair
                            : AirQuality.AirQualityEnum.Poor;
      await endpoint.set({
        airQuality:                            { airQuality: aq },
        pm25ConcentrationMeasurement:          { measuredValue: pm25 },
        pm10ConcentrationMeasurement:          { measuredValue: pm10 },
        carbonDioxideConcentrationMeasurement: { measuredValue: co2 },
      }).catch(() => {});
      const aqLabel = aq === AirQuality.AirQualityEnum.Good ? 'Good' : aq === AirQuality.AirQualityEnum.Fair ? 'Fair' : 'Poor';
      simLog(tag, `SIM PM2.5=${pm25} PM10=${pm10} CO2=${co2}ppm (${aqLabel})`);
    }, 60_000));
  }

  if (cfg.type === 'plug-energy') {
    timers.push(setInterval(async () => {
      const on    = endpoint.state.onOff?.onOff ?? false;
      const power = on ? Math.round(50 + Math.random() * 200) * 1000 : 0;
      await endpoint.set({
        electricalPowerMeasurement: {
          activePower:   power,
          activeCurrent: on ? Math.round(power / 220) : 0,
          voltage:       on ? 220_000 : 0,
          frequency:     on ? 60_000  : 0,
        },
      }).catch(() => {});
      if (on) simLog(tag, `SIM 소비전력=${(power/1000).toFixed(0)}W`);
    }, 10_000));
  }

  if (cfg.type === 'washer') {
    const runCycle = async () => {
      simLog(tag, 'SIM 세탁 시작 (2분)');
      await endpoint.set({ operationalState: { operationalState: 1, countdownTime: 120 } }).catch(() => {});
      await new Promise(r => setTimeout(r, 120_000));
      await endpoint.set({ operationalState: { operationalState: 0, countdownTime: null } }).catch(() => {});
      simLog(tag, 'SIM 세탁 완료');
    };
    const t = setTimeout(() => {
      runCycle();
      timers.push(setInterval(runCycle, 300_000));
    }, 60_000);
    timers.push(t);
  }

  if (cfg.type === 'contact-sensor') {
    const interval    = cfg.id === 'entrance-motion' ? 30_000 : 300_000;
    const probability = cfg.id === 'entrance-motion' ? 0.25   : 0.05;
    timers.push(setInterval(async () => {
      if (Math.random() < probability) {
        simLog(tag, 'SIM 감지 발생');
        await endpoint.set({ booleanState: { stateValue: false } }).catch(() => {});
        setTimeout(async () => {
          await endpoint.set({ booleanState: { stateValue: true } }).catch(() => {});
          simLog(tag, 'SIM 감지 해제');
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

  const tag = LABEL[cfg.id];
  try {
    server.lifecycle.commissioned.on(()   => simLog(tag, '커미셔닝 완료'));
    server.lifecycle.decommissioned.on(() => simLog(tag, '커미셔닝 해제'));
  } catch {}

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
