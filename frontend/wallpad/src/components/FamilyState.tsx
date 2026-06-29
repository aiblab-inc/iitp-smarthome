import { useState } from 'react';
import type { Device, Space, AutomationRule } from '@omnihub/ui';

interface Props {
  devices: Device[];
  spaces: Space[];
  rules: AutomationRule[];
  onToggleRule: (ruleId: string, enabled: boolean) => void;
  onDeleteRule: (ruleId: string) => void;
  onCreateRule: (name: string, action: string, triggerEvents: string) => void;
}

export function FamilyState({ devices, spaces, rules, onToggleRule, onDeleteRule, onCreateRule }: Props) {
  const spaceCount  = spaces.length;
  const deviceCount = devices.length;

  const [showForm, setShowForm]         = useState(false);
  const [name, setName]                 = useState('');
  const [action, setAction]             = useState('');
  const [triggerEvents, setTriggerEvents] = useState('[]');

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim() || !action.trim()) return;
    onCreateRule(name.trim(), action.trim(), triggerEvents.trim() || '[]');
    setName('');
    setAction('');
    setTriggerEvents('[]');
    setShowForm(false);
  }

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

      <div className="system-divider" />
      <div className="col-subheader" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <span>자동화 규칙</span>
        {!showForm && (
          <button className="rule-add-btn" onClick={() => setShowForm(true)}>+</button>
        )}
      </div>

      <div className="rule-list">
        {rules.length === 0 && <div className="empty-msg">등록된 규칙 없음</div>}
        {rules.map(r => (
          <div key={r.rule_id} className={`rule-item${r.enabled ? ' enabled' : ''}`}>
            <span className="rule-name" title={r.action}>{r.name}</span>
            <div className="rule-actions">
              <button
                className={`rule-toggle${r.enabled ? ' on' : ''}`}
                onClick={() => onToggleRule(r.rule_id, !r.enabled)}
              >
                {r.enabled ? '켜짐' : '꺼짐'}
              </button>
              <button className="rule-del" onClick={() => onDeleteRule(r.rule_id)}>×</button>
            </div>
          </div>
        ))}
      </div>

      {showForm && (
        <form className="rule-form" onSubmit={handleSubmit}>
          <input
            className="rule-input"
            placeholder="규칙 이름"
            value={name}
            onChange={e => setName(e.target.value)}
            required
          />
          <textarea
            className="rule-input"
            placeholder="액션 (예: 거실 조명을 켜)"
            value={action}
            onChange={e => setAction(e.target.value)}
            rows={2}
            required
          />
          <input
            className="rule-input rule-input-mono"
            placeholder='트리거 JSON (기본: [])'
            value={triggerEvents}
            onChange={e => setTriggerEvents(e.target.value)}
          />
          <div className="rule-form-btns">
            <button type="submit" className="rule-save-btn">저장</button>
            <button type="button" className="rule-cancel-btn" onClick={() => setShowForm(false)}>취소</button>
          </div>
        </form>
      )}
    </section>
  );
}
