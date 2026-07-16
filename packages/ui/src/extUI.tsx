// 확장 전용 UI 선언적 렌더러(D32, extension-contract §3.1 ui · frontend.md §11-5-ui).
// 확장은 manifest 에 위젯 스키마만 선언하고 렌더 코드는 여기(1st-party)가 소유한다 — 확장 공급
// 마크업/JS 미수용. read-only 표시 한정(확장 툴 실행 UI 없음 — enable=무승격 전제 보존).
// 위젯 4종(text·stat·list·chart) + unknown 타입 = text 폴백(렌더러가 카탈로그보다 뒤처져도 안 깨짐).
import type { ReactNode } from 'react';

export interface ExtUILabel { en?: string; ko?: string }
export interface ExtUIField { key: string; label?: ExtUILabel; unit?: string }
export interface ExtUIWidget {
  widget: string;
  slot: string;
  fields?: ExtUIField[];      // stat
  template?: string;          // text (format_template 동형 {field} 치환)
  item_field?: string;        // list·chart — 슬롯 Hash 안의 배열 필드
  columns?: ExtUIField[];     // list
  x?: string;                 // chart — 배열 항목의 x 라벨 키
  y?: string;                 // chart — 배열 항목의 y 수치 키
}
export interface ExtUISchema {
  title: ExtUILabel;
  icon?: string;
  home_widget?: ExtUIWidget;
  page: ExtUIWidget[];
}
/** GET /api/extensions/{name}/ui 응답의 slots — 슬롯별 필드 값(JSON_PER_FIELD 디코드 결과). */
export type ExtSlots = Record<string, Record<string, unknown>>;
export interface ExtUIResponse { name: string; ui: ExtUISchema; slots: ExtSlots }

/** 표시명 해석 — ko 우선(한국어 소통 원칙), en 폴백. */
export function extLabel(l: ExtUILabel | undefined, fallback: string): string {
  return l?.ko || l?.en || fallback;
}

function fmtValue(v: unknown): string {
  if (v === null || v === undefined || v === '') return '—';
  if (typeof v === 'object') return JSON.stringify(v);
  return String(v);
}

/** format_template 동형 {field} 치환 — 미존재 필드는 '—'(프롬프트 SafeFormatter 의 UI 대응). */
export function formatExtTemplate(template: string, data: Record<string, unknown>): string {
  return template.replace(/\{([A-Za-z0-9_]+)\}/g, (_, key: string) => fmtValue(data[key]));
}

function TextWidget({ widget, data }: { widget: ExtUIWidget; data: Record<string, unknown> }) {
  return <p className="extui-text">{formatExtTemplate(widget.template ?? '', data)}</p>;
}

function StatWidget({ widget, data }: { widget: ExtUIWidget; data: Record<string, unknown> }) {
  const fields = widget.fields ?? [];
  return (
    <div className="extui-stats">
      {fields.map((f) => (
        <div className="extui-stat" key={f.key}>
          <span className="extui-stat-label">{extLabel(f.label, f.key)}</span>
          <span className="extui-stat-value">
            {fmtValue(data[f.key])}
            {f.unit && data[f.key] != null && data[f.key] !== '' ? <span className="extui-stat-unit">{f.unit}</span> : null}
          </span>
        </div>
      ))}
    </div>
  );
}

/** list·chart 공용 — 슬롯의 item_field 가 객체 배열일 때만 유효(아니면 빈 배열). */
export function extItems(widget: ExtUIWidget, data: Record<string, unknown>): Record<string, unknown>[] {
  const raw = widget.item_field ? data[widget.item_field] : undefined;
  if (!Array.isArray(raw)) return [];
  return raw.filter((it): it is Record<string, unknown> => typeof it === 'object' && it !== null);
}

function ListWidget({ widget, data }: { widget: ExtUIWidget; data: Record<string, unknown> }) {
  const items = extItems(widget, data);
  const columns = widget.columns ?? [];
  if (!items.length || !columns.length) return <p className="extui-empty">표시할 데이터가 없습니다</p>;
  return (
    <table className="extui-list">
      <thead>
        <tr>{columns.map((c) => <th key={c.key}>{extLabel(c.label, c.key)}</th>)}</tr>
      </thead>
      <tbody>
        {items.map((it, i) => (
          <tr key={i}>
            {columns.map((c) => (
              <td key={c.key}>
                {fmtValue(it[c.key])}
                {c.unit && it[c.key] != null ? c.unit : ''}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** chart 데이터 추출 — y 가 수치인 항목만(문자 수치는 Number 변환 수용). */
export function extChartPoints(widget: ExtUIWidget, data: Record<string, unknown>): { x: string; y: number }[] {
  if (!widget.x || !widget.y) return [];
  return extItems(widget, data)
    .map((it) => ({ x: fmtValue(it[widget.x!]), y: Number(it[widget.y!]) }))
    .filter((p) => Number.isFinite(p.y));
}

// 단일 시리즈 라인(슬롯 내 배열 한정 — 서버 시계열 이력 없음, D32). 단일 시리즈라 범례 없음(제목이
// 시리즈명). 2px 라인·recessive 축·텍스트는 텍스트 토큰(시리즈색 미사용) — dataviz 규칙.
function ChartWidget({ widget, data }: { widget: ExtUIWidget; data: Record<string, unknown> }) {
  const pts = extChartPoints(widget, data);
  if (pts.length < 2) return <p className="extui-empty">표시할 데이터가 없습니다</p>;
  const W = 320; const H = 120; const PAD = { l: 8, r: 44, t: 12, b: 20 };
  const ys = pts.map((p) => p.y);
  let yMin = Math.min(...ys); let yMax = Math.max(...ys);
  if (yMin === yMax) { yMin -= 1; yMax += 1; }
  const sx = (i: number) => PAD.l + (i / (pts.length - 1)) * (W - PAD.l - PAD.r);
  const sy = (y: number) => PAD.t + (1 - (y - yMin) / (yMax - yMin)) * (H - PAD.t - PAD.b);
  const line = pts.map((p, i) => `${sx(i).toFixed(1)},${sy(p.y).toFixed(1)}`).join(' ');
  const last = pts[pts.length - 1];
  return (
    <svg className="extui-chart" viewBox={`0 0 ${W} ${H}`} role="img" aria-label={pts.map((p) => `${p.x} ${p.y}`).join(', ')}>
      <line x1={PAD.l} y1={sy(yMin)} x2={W - PAD.r} y2={sy(yMin)} className="extui-chart-axis" />
      <polyline points={line} className="extui-chart-line" fill="none" />
      {pts.map((p, i) => (
        <circle key={i} cx={sx(i)} cy={sy(p.y)} r={3} className="extui-chart-dot">
          <title>{`${p.x}: ${p.y}`}</title>
        </circle>
      ))}
      {/* 직접 라벨 = 마지막 값만(전 포인트 숫자 라벨 금지) · x 양끝 라벨 — 텍스트 토큰 */}
      <text x={W - PAD.r + 6} y={sy(last.y) + 4} className="extui-chart-label">{last.y}</text>
      <text x={PAD.l} y={H - 4} className="extui-chart-tick">{pts[0].x}</text>
      <text x={W - PAD.r} y={H - 4} textAnchor="end" className="extui-chart-tick">{last.x}</text>
    </svg>
  );
}

// unknown 타입 폴백: template 이 있으면 text 로, 없으면 슬롯 필드 나열(graceful degrade — D32).
function FallbackWidget({ widget, data }: { widget: ExtUIWidget; data: Record<string, unknown> }) {
  if (widget.template) return <TextWidget widget={widget} data={data} />;
  const keys = Object.keys(data);
  if (!keys.length) return <p className="extui-empty">표시할 데이터가 없습니다</p>;
  return (
    <dl className="extui-fallback">
      {keys.map((k) => (
        <div key={k}><dt>{k}</dt><dd>{fmtValue(data[k])}</dd></div>
      ))}
    </dl>
  );
}

export function ExtWidgetView({ widget, slots }: { widget: ExtUIWidget; slots: ExtSlots }) {
  const data = slots[widget.slot] ?? {};
  switch (widget.widget) {
    case 'text': return <TextWidget widget={widget} data={data} />;
    case 'stat': return <StatWidget widget={widget} data={data} />;
    case 'list': return <ListWidget widget={widget} data={data} />;
    case 'chart': return <ChartWidget widget={widget} data={data} />;
    default: return <FallbackWidget widget={widget} data={data} />;
  }
}

/** /ext/{name} 풀페이지 — ui.page[] 위젯 세로 스택(각 위젯 = 카드). */
export function ExtPageView({ ui, slots }: { ui: ExtUISchema; slots: ExtSlots }): ReactNode {
  return (
    <div className="extui-page">
      {ui.page.map((w, i) => (
        <section className="extui-widget-card" key={i}>
          <ExtWidgetView widget={w} slots={slots} />
        </section>
      ))}
    </div>
  );
}
