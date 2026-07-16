// /ext/{name} — 확장 전용 UI 풀페이지(D32, §11-5-ui). resident 가시(관리 아님 — admin 표면은
// /admin/extensions). ui.page[] 선언적 위젯 스택을 @omnihub/ui 렌더러로 그린다. read-only —
// 액션 UI 없음(확장 툴 실행은 chat→Agent 경로, enable=무승격 전제 보존). 데이터·라이브 동기는
// ExtUIContext 단일 소스(ext_state_changed refetch)라 이 화면은 순수 표시다.
import { useParams, Link } from 'react-router-dom';
import { ExtPageView, extLabel } from '@omnihub/ui';
import { useExtUI } from '../ExtUIContext';

export function ExtensionPage() {
  const { name = '' } = useParams();
  const { entries, loading } = useExtUI();
  const entry = entries.find((e) => e.name === name);

  if (!entry) {
    return (
      <div className="ext-page">
        <div className="ext-page-fallback">
          {loading ? '불러오는 중…' : (
            <>
              <p>이 확장의 화면을 사용할 수 없습니다 — 실행 중이 아니거나 전용 화면(ui)을 선언하지 않은 확장입니다.</p>
              <p><Link to="/admin/extensions">확장 서비스 설정에서 상태 확인 →</Link></p>
            </>
          )}
        </div>
      </div>
    );
  }
  return (
    <div className="ext-page">
      <header className="ext-page-head">
        <h1>{extLabel(entry.ui.title, entry.name)}</h1>
      </header>
      <ExtPageView ui={entry.ui} slots={entry.slots} />
    </div>
  );
}
