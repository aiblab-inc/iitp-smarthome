import type { Device, Space } from '../types';

interface Props {
  devices: Device[];
  spaces: Space[];
}

export function FamilyState({ devices, spaces }: Props) {
  const spaceCount  = spaces.length;
  const deviceCount = devices.length;

  return (
    <section className="col col-family">
      <div className="col-header">System</div>
      <div className="system-stat">
        <div className="stat-item">
          <span className="stat-label">공간</span>
          <span className="stat-val">{spaceCount}</span>
        </div>
        <div className="stat-item">
          <span className="stat-label">기기</span>
          <span className="stat-val">{deviceCount}</span>
        </div>
        <div className="stat-item">
          <span className="stat-label">인증</span>
          <span className="stat-val mock">MOCK</span>
        </div>
      </div>
      <div className="system-divider" />
      <div className="col-subheader">공간 목록</div>
      <ul className="space-list">
        {spaces.map(s => {
          const cnt = devices.filter(d => d.space_id === s.id).length;
          return (
            <li key={s.id} className="space-list-item">
              <span className="space-name">{s.name}</span>
              <span className="space-cnt">{cnt}개</span>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
