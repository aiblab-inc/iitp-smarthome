// M2 household (`/admin/household`) — 세대 설정 singleton-config 화면(§11-10 M2). 컬렉션이 아니라
// 인라인 설정 폼(표·모달 없음). bootstrap(setup M1)이 초기 설정하고 본 화면에서 수정한다.
// Read=GET /api/household(prefill, resident) · Write=PUT(household_name·address·timezone·locale 수용,
// lat/lon 은 서버가 주소→Kakao 파생 read-only). not critical. WS 미구동 → 저장 후 refetch(②).
import { useEffect, useState } from 'react';
import { apiGet, apiPut } from '../api';
import { geocodeNotice } from '../geocodeNotice';
import { useToasts } from '../components/toast';

// 백엔드 GET 응답 = map[string]string(미설정 키 부재, 빈 세대 `{}`). lat/lon 은 파생·read-only.
type HouseholdSnapshot = Partial<Record<'household_name' | 'address' | 'timezone' | 'locale' | 'lat' | 'lon', string>>;

// 입력 가능 4필드. tz·locale 은 빈 세대에서도 백엔드 set-if-missing 기본과 일치하도록 기본값 표시.
const DEFAULT_TIMEZONE = 'Asia/Seoul';
const DEFAULT_LOCALE = 'ko';

// timezone = IANA select(기본 Asia/Seoul). 단일세대 전제라 주요 존만 큐레이트(필요 시 확장).
const TIMEZONES = ['Asia/Seoul', 'Asia/Tokyo', 'Asia/Shanghai', 'America/New_York', 'America/Los_Angeles', 'Europe/London', 'UTC'];
const LOCALES: { value: string; label: string }[] = [
  { value: 'ko', label: '한국어 (ko)' },
  { value: 'en', label: 'English (en)' },
];

export function HouseholdAdmin() {
  const [householdName, setHouseholdName] = useState('');
  const [address, setAddress] = useState('');
  const [timezone, setTimezone] = useState(DEFAULT_TIMEZONE);
  const [locale, setLocale] = useState(DEFAULT_LOCALE);
  // lat/lon 은 refetch 로만 갱신되는 파생값(PUT 응답은 좌표를 echo 하지 않음) — 제출 폼이 아닌 서버 상태에 바인딩.
  const [coords, setCoords] = useState<{ lat?: string; lon?: string }>({});
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState(false);
  const [saving, setSaving] = useState(false);
  const { push } = useToasts();

  // prefill — 빈 세대(`{}`)면 tz·locale 은 기본값 유지(백엔드 set-if-missing 과 화면 일치).
  const load = () =>
    apiGet<HouseholdSnapshot>('/api/household')
      .then((hh) => {
        setHouseholdName(hh.household_name ?? '');
        setAddress(hh.address ?? '');
        setTimezone(hh.timezone || DEFAULT_TIMEZONE);
        setLocale(hh.locale || DEFAULT_LOCALE);
        setCoords({ lat: hh.lat, lon: hh.lon });
        setLoadError(false);
      })
      .catch(() => setLoadError(true))
      .finally(() => setLoading(false));

  useEffect(() => { void load(); }, []);

  // 편집 화면 = partial save 허용(setup 스텝3의 all-required 게이트 복사 금지). 백엔드가 ≥1 필드 upsert·
  // 빈 바디는 400 → 그때만 차단. lat/lon 은 클라가 보내지 않음(서버 파생). 저장 후 refetch 로 좌표 갱신.
  const save = async () => {
    setSaving(true);
    try {
      const saved = await apiPut<{ geocode?: string }>('/api/household', {
        household_name: householdName.trim(),
        address: address.trim(),
        timezone,
        locale,
      });
      // 좌표 파생 실패는 저장 실패가 아니다 — 안내만 띄우되 놓치지 않도록 종 이력에 남긴다
      // (persist=true). 문구 자체가 "저장되었지만 …" 이라 성공 토스트를 겸한다.
      const notice = geocodeNotice(saved?.geocode);
      if (notice) push('info', notice, true);
      else push('info', '세대 설정 저장됨');
      await load();
    } catch {
      push('err', '저장 실패');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="admin-screen">
      <div className="admin-head">
        <h2>세대 설정</h2>
        <button className="btn-cta" onClick={() => void save()} disabled={loading || saving}>
          {saving ? '저장 중…' : '저장'}
        </button>
      </div>

      {loading ? (
        <p className="admin-note">불러오는 중…</p>
      ) : loadError ? (
        <div className="admin-banner err">세대 설정을 불러오지 못했습니다. <button className="btn-link" onClick={() => { setLoading(true); void load(); }}>다시 시도</button></div>
      ) : (
        <form className="settings-form" onSubmit={(e) => { e.preventDefault(); void save(); }}>
          <label>
            세대 이름
            <input value={householdName} onChange={(e) => setHouseholdName(e.target.value)} placeholder="우리집" />
            <span className="field-hint">UI 인사·알림 발신자명·agent 호칭.</span>
          </label>

          <label>
            주소
            <input value={address} onChange={(e) => setAddress(e.target.value)} placeholder="서울시 강남구 …" />
            <span className="field-hint">날씨·재실(presence) 소스 — 저장 시 좌표를 자동 파생합니다.</span>
          </label>

          <div className="field-row">
            <span className="field-derived">위도(lat): <b>{coords.lat ?? '—'}</b></span>
            <span className="field-derived">경도(lon): <b>{coords.lon ?? '—'}</b></span>
            <span className="field-hint">주소에서 서버가 파생(읽기 전용).</span>
          </div>

          <label>
            시간대
            <select value={timezone} onChange={(e) => setTimezone(e.target.value)}>
              {TIMEZONES.map((tz) => <option key={tz} value={tz}>{tz}</option>)}
            </select>
            <span className="field-hint">스케줄러 자동화 시각 기준.</span>
          </label>

          <label>
            기본 언어
            <select value={locale} onChange={(e) => setLocale(e.target.value)}>
              {LOCALES.map((l) => <option key={l.value} value={l.value}>{l.label}</option>)}
            </select>
            <span className="field-hint">UI·agent 응답·알림 템플릿.</span>
          </label>
        </form>
      )}
    </div>
  );
}
