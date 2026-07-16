// 홈 glance 위젯 스트립(D32, §11-5-ui) — ui.home_widget 을 선언한 running 확장의 카드 나열.
// 카드 클릭 = /ext/{name} 풀페이지 이동. 데이터는 ExtUIContext 단일 소스(ext_state_changed 라이브).
import { useNavigate } from 'react-router-dom';
import { ExtWidgetView, extLabel } from '@omnihub/ui';
import { useExtUI } from '../ExtUIContext';

export function ExtGlanceRow() {
  const { entries } = useExtUI();
  const navigate = useNavigate();
  const withWidget = entries.filter((e) => e.ui.home_widget);
  if (!withWidget.length) return null;
  return (
    <div className="ext-glance-row">
      {withWidget.map((e) => (
        <button
          key={e.name}
          type="button"
          className="ext-glance-card"
          onClick={() => navigate(`/ext/${encodeURIComponent(e.name)}`)}
          title={`${extLabel(e.ui.title, e.name)} 상세 보기`}
        >
          <span className="ext-glance-title">{extLabel(e.ui.title, e.name)}</span>
          <ExtWidgetView widget={e.ui.home_widget!} slots={e.slots} />
        </button>
      ))}
    </div>
  );
}
