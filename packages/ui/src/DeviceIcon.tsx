import React from 'react';

// Load Matter Device SVG icons dynamically from packages/device-canon/icons
const svgGlob = import.meta.glob<string>('../../device-canon/icons/*.svg', {
  query: '?raw',
  import: 'default',
  eager: true,
});

// Build a clean map of iconName -> raw SVG inner content
export const iconMap: { [name: string]: string } = {};
Object.entries(svgGlob).forEach(([filepath, content]) => {
  const contentStr = content as string;
  const filename = filepath.split('/').pop() || '';
  const iconName = filename.replace('.svg', '');
  
  // Extract only the inner nodes of <svg> using regex to prevent outer svg tag collisions
  const match = contentStr.match(/<svg[^>]*>([\s\S]*?)<\/svg>/i);
  if (match && match[1]) {
    iconMap[iconName] = match[1];
  } else {
    iconMap[iconName] = contentStr;
  }
});

// List of Matter-supported device types with custom labels and icons
export const SUPPORTED_ICONS = [
  { value: 'bulb', label: '💡 조명 (bulb)' },
  { value: 'light', label: '💡 조명 (light)' },
  { value: 'switch', label: '🔌 스위치 (switch)' },
  { value: 'plug', label: '🔌 플러그 (plug)' },
  { value: 'outlet', label: '🔌 아웃렛 (outlet)' },
  { value: 'lock', label: '🔒 도어락 (lock)' },
  { value: 'doorbell', label: '🔔 초인종 (doorbell)' },
  { value: 'camera', label: '📷 카메라 (camera)' },
  { value: 'thermometer', label: '🌡️ 온도계 (thermometer)' },
  { value: 'humidity', label: '💧 습도계 (humidity)' },
  { value: 'thermostat', label: '🌡️ 온도조절기 (thermostat)' },
  { value: 'ac', label: '❄️ 에어컨 (ac)' },
  { value: 'fan', label: '🌀 송풍기 (fan)' },
  { value: 'air', label: '🌀 공기청정기 (air)' },
  { value: 'heater', label: '🔥 히터 (heater)' },
  { value: 'window', label: '🪟 창문 (window)' },
  { value: 'blind', label: '🪟 블라인드 (blind)' },
  { value: 'curtain', label: '🪟 커튼 (curtain)' },
  { value: 'door', label: '🚪 문 (door)' },
  { value: 'leak', label: '💧 누수감지기 (leak)' },
  { value: 'smoke', label: '🔥 연기감지기 (smoke)' },
  { value: 'co2', label: '📟 이산화탄소감지기 (co2)' },
  { value: 'light-sensor', label: '☀️ 조도센서 (light-sensor)' },
  { value: 'motion', label: '🏃 동작감지기 (motion)' },
  { value: 'contact', label: '🚪 접촉감지기 (contact)' },
  { value: 'speaker', label: '🔊 스피커 (speaker)' },
  { value: 'display', label: '🖥️ 디스플레이 (display)' },
  { value: 'tv', label: '📺 TV (tv)' },
  { value: 'fridge', label: '❄️ 냉장고 (fridge)' },
  { value: 'cooktop', label: '🍳 쿡탑 (cooktop)' },
  { value: 'oven', label: '🍳 오븐 (oven)' },
  { value: 'microwave', label: '🍳 전자레인지 (microwave)' },
  { value: 'hood', label: '💨 레인지후드 (hood)' },
  { value: 'vacuum', label: '🧹 로봇청소기 (vacuum)' },
  { value: 'evse', label: '⚡ 전기차충전기 (evse)' },
  { value: 'meter', label: '📊 계량기 (meter)' },
  { value: 'valve', label: '🚰 밸브 (valve)' },
  { value: 'pump', label: '🚰 펌프 (pump)' },
  { value: 'bolt', label: '⚡ 전력 (bolt)' },
  { value: 'controller', label: '🎛️ 컨트롤러 (controller)' },
  { value: 'target', label: '🎯 대상 (target)' },
  { value: 'sensor', label: '📟 센서 (sensor)' },
  { value: 'generic', label: '📦 일반 (generic)' }
];

export const DeviceIcon = ({ type, size = 16, className = "", style }: { type: string; size?: number; className?: string; style?: React.CSSProperties }) => {
  // Map legacy types to new icon names for backward compatibility
  const iconKey = type === 'light' ? 'bulb' : type === 'sensor' ? 'thermometer' : type;
  const innerHTML = iconMap[iconKey] || iconMap['generic'] || '';

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      style={style}
      dangerouslySetInnerHTML={{ __html: innerHTML }}
    />
  );
};
