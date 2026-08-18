import React, { useState, useEffect, useRef, useMemo } from 'react';
import './setup.css';
import { authClient, setupClient } from './auth';
import { apiGet, apiPost, apiPut } from './api';
import { addRoom, renameRoom, deleteRoom, resizeRoom, roomDimensions } from './floorplanOps';
import { planSpaceReconcile } from './spaceReconcile';
import { geocodeNotice } from './geocodeNotice';

// 임시 비밀번호 생성(8자+ 보장) — 관리자가 가족에 직접 핸드오프, 세대원이 /프로필에서 변경(설계 §11-12·§11-13).
function genTempPassword(): string {
  const buf = new Uint8Array(9);
  crypto.getRandomValues(buf);
  return 'Oh' + btoa(String.fromCharCode(...buf)).replace(/[+/=]/g, 'x').slice(0, 10);
}
import {
  Point,
  Wall,
  Room,
  Door,
  CartesianData
} from '@omnihub/ui';

// 2D Floorplan Presets (Simplified: Only Points and Rooms)
const PRESETS: { [key: string]: CartesianData } = {
  flat_59_2bay: {
    width: 8,
    height: 9,
    points: {
      p1: { x: 0, y: 0 },
      p2: { x: 3.5, y: 0 },
      p3: { x: 8, y: 0 },
      p4: { x: 0, y: 3.5 },
      p5: { x: 3.5, y: 3.5 },
      p6: { x: 5.5, y: 3.5 },
      p7: { x: 8, y: 3.5 },
      p8: { x: 0, y: 6.0 },
      p9: { x: 3.5, y: 6.0 },
      p10: { x: 8, y: 6.0 },
      p11: { x: 0, y: 9 },
      p12: { x: 3.5, y: 9 },
      p13: { x: 8, y: 9 }
    },
    walls: [],
    rooms: [
      { id: 'bedroom1', name: '침실 1 (안방)', corners: ['p1', 'p2', 'p5', 'p4'] },
      { id: 'living', name: '거실', corners: ['p2', 'p3', 'p7', 'p6', 'p5'] },
      { id: 'kitchen', name: '주방/식당', corners: ['p4', 'p5', 'p9', 'p8'] },
      { id: 'bedroom2', name: '침실 2', corners: ['p5', 'p7', 'p10', 'p9'] },
      { id: 'balcony', name: '발코니', corners: ['p8', 'p10', 'p13', 'p11'] }
    ],
    devices: [],
    doors: []
  },
  flat_84_3bay: {
    width: 12,
    height: 10,
    points: {
      p1: { x: 0, y: 0 },
      p2: { x: 3.2, y: 0 },
      p3: { x: 5.2, y: 0 },
      p4: { x: 7.5, y: 0 },
      p5: { x: 12.0, y: 0 },
      p6: { x: 0, y: 3.5 },
      p7: { x: 3.2, y: 3.5 },
      p8: { x: 5.2, y: 3.5 },
      p9: { x: 7.5, y: 3.5 },
      p10: { x: 12.0, y: 3.5 },
      p11: { x: 3.2, y: 5.5 },
      p12: { x: 7.5, y: 5.5 },
      p14: { x: 0, y: 10.0 },
      p15: { x: 3.2, y: 10.0 },
      p16: { x: 7.5, y: 10.0 },
      p17: { x: 12.0, y: 10.0 }
    },
    walls: [],
    rooms: [
      { id: 'bedroom2', name: '침실 2', corners: ['p1', 'p2', 'p7', 'p6'] },
      { id: 'bathroom1', name: '공용 욕실', corners: ['p2', 'p3', 'p8', 'p7'] },
      { id: 'kitchen', name: '주방 / 식당', corners: ['p3', 'p4', 'p9', 'p8'] },
      { id: 'bathroom2', name: '부부 욕실', corners: ['p4', 'p5', 'p10', 'p9'] },
      { id: 'bedroom3', name: '침실 3', corners: ['p6', 'p7', 'p15', 'p14'] },
      { id: 'corridor', name: '복도 / 현관', corners: ['p7', 'p8', 'p9', 'p12', 'p11'] },
      { id: 'living', name: '거실', corners: ['p11', 'p12', 'p16', 'p15'] },
      { id: 'master_bedroom', name: '안방 (침실 1)', corners: ['p9', 'p10', 'p17', 'p16', 'p12'] }
    ],
    devices: [],
    doors: []
  }
};


export function SetupWizard() {
  const [step, setStep] = useState(1);
  const [loading, setLoading] = useState(true); // Start as loading to check status first
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  // 비차단 안내(저장은 성공했으나 부수 파생이 실패한 경우 등) — errorMsg 와 달리 흐름을 막지 않는다.
  const [noticeMsg, setNoticeMsg] = useState<string | null>(null);

  // Step 1: Admin account — username(로그인 아이디, 불변)과 name(표시이름)은 별개 필드(v0.17.0).
  const [adminEmail, setAdminEmail] = useState('');
  const [adminUsername, setAdminUsername] = useState('');
  const [adminName, setAdminName] = useState('');
  const [adminPassword, setAdminPassword] = useState('');
  const [adminPasswordConfirm, setAdminPasswordConfirm] = useState('');

  // Step 2: Login / Session / Resume — refresh token 은 httpOnly 쿠키(v0.17.0)라 스토리지로 세션을
  // 판정할 수 없다. `authed` = 마운트 시 restoreSession(서버 왕복 silent-refresh)으로 초기화.
  const [authed, setAuthed] = useState(false);
  const [loginUsername, setLoginUsername] = useState('');
  const [loginPassword, setLoginPassword] = useState('');

  // Step 3: Household
  const [householdName, setHouseholdName] = useState('우리집');
  const [address, setAddress] = useState('');
  const [timezone, setTimezone] = useState('Asia/Seoul');
  const [locale, setLocale] = useState('ko');

  // Step 4: Floorplan Layout (Interactive 2D Space Editor)
  const [layoutData, setLayoutData] = useState<CartesianData>(PRESETS.flat_59_2bay);
  const [newSpaceName, setNewSpaceName] = useState('');
  const [selectedRoomId, setSelectedRoomId] = useState<string | null>(null);
  const svgRef = useRef<SVGSVGElement | null>(null);
  const [templates, setTemplates] = useState<{ id: string; label: string; area_m2: number; bay: number }[]>([]);

  // 2D SVG Coordinate mapping helpers (converts meters to SVG viewBox pixels)
  const scale = 32; // slightly smaller scale for wizard preview
  const offsetX = 20;
  const offsetY = 20;

  const mToPxX = (x: number) => x * scale + offsetX;
  const mToPxY = (y: number) => y * scale + offsetY;
  
  const pxToMX = (px: number) => (px - offsetX) / scale;
  const pxToMY = (py: number) => (py - offsetY) / scale;

  // 세대원 = 이름·아이디(·이메일)만(setup 은 minimal 생성 — admin.createUser, §11-13 "신규 아이디만").
  // 전원 resident 자동배정(seed assign_on_activation) — caregiver/admin 지정은 운영 화면 M6/M7
  // (/admin/members) 책임(setup 은 역할 선택을 두지 않는다 — createUser 가 role 미전달이라 무동작이었음).
  // 상세 5레이어 프로필도 M6 에서 편집한다(setup 에서 수집 안 함).
  interface MemberProfile {
    name: string;               // 표시이름
    role: string;               // 'admin'(본인 skip 마커) | 'resident' — setup 내부용(사용자 선택 아님)
    username?: string;          // 로그인 아이디(불변, v0.17.0 식별자) — admin 항목은 표시용
    email?: string;             // 연락·복구용 이메일 (createUser 필수 — 미입력 시 가상 생성)
  }

  // Step 5: Family Members (Default to including the registered Admin)
  const [members, setMembers] = useState<MemberProfile[]>(() => {
    const savedName = localStorage.getItem('admin_name') || '관리자';
    const savedUsername = localStorage.getItem('admin_username') || 'admin';
    const savedEmail = localStorage.getItem('admin_email') || 'admin@example.com';
    return [{ name: `${savedName} (나)`, username: savedUsername, email: savedEmail, role: 'admin' }];
  });
  const [newMemberName, setNewMemberName] = useState('');
  const [newMemberUsername, setNewMemberUsername] = useState('');
  const [newMemberEmail, setNewMemberEmail] = useState('');
  // step5 에서 SDK 로 생성한 세대원의 임시 자격 — step6(완료)에서 관리자에게 핸드오프용으로 표시.
  const [createdCreds, setCreatedCreds] = useState<{ name: string; username: string; email: string; password: string }[]>([]);

  // Derive selected room metadata
  const selectedRoom = useMemo(() => {
    return layoutData.rooms.find(r => r.id === selectedRoomId) || null;
  }, [layoutData.rooms, selectedRoomId]);

  const selectedRoomDimensions = useMemo(
    () => roomDimensions(layoutData, selectedRoomId ?? ''),
    [layoutData, selectedRoomId]
  );

  // Load a preset template from backend/assets
  const loadTemplate = async (templateId: string) => {
    try {
      const raw = await fetch(`/assets/floorplan-templates/${templateId}/plan.json`).then(r => r.json());
      // 템플릿 rooms 는 default_name(§13-7 프리셋 원본) → 편집기 Room.name 으로 hydrate.
      // 인스턴스화 시 POST /api/spaces 로 등록되어 세대주가 수정 가능(런타임 정본=spaces).
      const res: CartesianData = {
        ...raw,
        rooms: (raw.rooms ?? []).map((r: any) => ({ ...r, name: r.name ?? r.default_name ?? '' })),
      };
      setLayoutData(res);
      setSelectedRoomId(null); // Reset selection
    } catch (err) {
      console.error('Failed to load floorplan template:', err);
      // Fallback to local PRESET if fetch fails
      if (PRESETS[templateId]) {
        setLayoutData(PRESETS[templateId]);
        setSelectedRoomId(null);
      }
    }
  };

  // setup.css 의 전역 스타일(body 가운데 정렬·팔레트)을 마법사가 떠 있는 동안에만 적용.
  // 언마운트 시 해제 → SPA 셸 라우트로 돌아가면 body 가 일반 block 으로 복귀(누수 차단).
  useEffect(() => {
    document.body.classList.add('setup-mode');
    return () => document.body.classList.remove('setup-mode');
  }, []);

  // Fetch templates manifest on mount
  useEffect(() => {
    const fetchTemplates = async () => {
      try {
        const res = await fetch('/assets/floorplan-templates/manifest.json').then(r => r.json());
        if (res.templates) {
          setTemplates(res.templates);
        }
      } catch (err) {
        console.warn('Failed to fetch templates manifest:', err);
        // Fallback default list
        setTemplates([
          { id: "59-2bay-flat", label: "59㎡ 2bay 판상형", area_m2: 59, bay: 2 },
          { id: "84-3bay-flat", label: "84㎡ 3bay 판상형", area_m2: 84, bay: 3 }
        ]);
      }
    };
    fetchTemplates();
  }, []);

  // Resize a room along width/height axis (Room-level Transform, Option A)
  // 핸들러 = 공유 순수 ops 위임(floorplanOps). 마크업·UX 불변, 로직만 단일화(admin 구조 편집과 공유).
  const handleResizeRoom = (roomId: string, axis: 'width' | 'height', newValue: number) => {
    setLayoutData(prev => resizeRoom(prev, roomId, axis, newValue));
  };

  const handleRenameRoom = (roomId: string, newName: string) => {
    setLayoutData(prev => renameRoom(prev, roomId, newName));
  };

  const handleAddRoom = () => {
    const name = newSpaceName.trim() || `새 공간 ${layoutData.rooms.length + 1}`;
    setLayoutData(prev => addRoom(prev, name).data);
    setNewSpaceName('');
  };

  const handleDeleteRoom = (roomId: string) => {
    setLayoutData(prev => deleteRoom(prev, roomId));
  };


  // Detect setup status on mount. 세션 유무는 restoreSession(서버 왕복)으로 판정 — refresh token 이
  // httpOnly 쿠키(v0.17.0)라 캐시(getCachedUser)만으로는 쿠키 생사를 알 수 없다.
  // configured/missing 집계는 keyless `GET /api/setup/status`(apiGet=fetchWithStepUp, 무세션 허용).
  useEffect(() => {
    const checkSetupStatus = async () => {
      try {
        const hasSession = !!(await authClient.restoreSession().catch(() => null));
        setAuthed(hasSession);

        const res = await apiGet<{ configured?: boolean; missing?: string[] }>('/api/setup/status').catch(() => null);
        if (!res) {
          setLoading(false);
          return;
        }

        if (res.configured) {
          window.location.href = '/';
          return;
        }

        const missing = res.missing || [];
        if (missing.includes('admin')) {
          setStep(1);
        } else if (!hasSession) {
          setStep(2);
        } else if (missing.includes('address')) {
          setStep(3);
        } else if (missing.includes('spaces')) {
          setStep(4);
        } else {
          setStep(5);
        }
      } catch (err) {
        console.warn('Failed to fetch setup status, starting from step 1:', err);
      } finally {
        setLoading(false);
      }
    };

    checkSetupStatus();
  }, []);

  const handleNext = async () => {
    setErrorMsg(null);
    setNoticeMsg(null);
    setLoading(true);

    try {
      if (step === 1) {
        if (!adminEmail || !adminUsername || !adminName || !adminPassword) {
          throw new Error('모든 필드를 입력해 주세요.');
        }
        if (adminPassword !== adminPasswordConfirm) {
          throw new Error('비밀번호가 일치하지 않습니다.');
        }

        // 최초 관리자 생성 = aib-auth setup 부트스트랩(설계 frontend.md:387 — AuthSetupClient).
        // `/idp/setup/bootstrap` 무세션 호출(scope·role·client 는 서버 SEED_FILE 이 적용).
        const username = adminUsername.trim().toLowerCase();
        await setupClient.bootstrap({ admin: { username, email: adminEmail, password: adminPassword, name: adminName } });
        // keystone(best-effort) — 부트스트랩은 토큰을 반환하지 않으므로 즉시 SDK 세션을 확립해 step2 를
        // 자동 통과시킨다. 실패해도(예: 가입 모드별 추가 게이트) step2 의 [다음] 은 !authed 면 비활성이라
        // 사용자가 로그인 폼으로 복구한다 — 여기서 throw 하면 catch→재시도가 bootstrap 을 재호출해
        // 409(already-bootstrapped) 영구 stuck 이 되므로 keystone 은 절대 흐름을 막지 않는다.
        try {
          await authClient.login({ username, passwordHash: adminPassword });
          setAuthed(true);
        } catch { /* 세션 미확립 → step2 로그인 폼으로 폴백(다음-게이트가 세션 보장) */ }
        localStorage.setItem('admin_username', username);
        localStorage.setItem('admin_name', adminName);
        localStorage.setItem('admin_email', adminEmail);
        setMembers([{ name: `${adminName} (나)`, username, email: adminEmail, role: 'admin' }]);
        setStep(2);
      }
      else if (step === 2) {
        setStep(3);
      } 
      else if (step === 3) {
        if (!householdName || !address) {
          throw new Error('세대 이름과 주소를 입력해 주세요.');
        }
        // 응답의 `geocode` = 주소→lat/lon 서버 파생 결과. 실패해도 저장은 성공이므로
        // 흐름을 막지 않고 안내만 띄운다(조용한 반쪽 성공 방지 — geocodeNotice 주석 참조).
        const saved = await apiPut<{ geocode?: string }>('/api/household', {
          household_name: householdName,
          address,
          timezone,
          locale
        });
        setNoticeMsg(geocodeNotice(saved?.geocode));

        setStep(4);
      } 
      else if (step === 4) {
        if (layoutData.rooms.length === 0) {
          throw new Error('최소 하나 이상의 공간을 등록해야 합니다.');
        }
        
        // 1. Save standard spaces to backend & build ID mapping.
        // POST /api/spaces 는 append-only(중복명 허용) — 멱등은 클라 reconcile 책임(frontend.md §11-12).
        // reconcile 판단(재사용/신규)은 planSpaceReconcile 로 분리(회귀 테스트 가능), POST 만 여기서 수행.
        const existingSpaces = await apiGet<{ id: string; name: string }[]>('/api/spaces').catch(() => []);
        const plan = planSpaceReconcile(existingSpaces ?? [], layoutData.rooms);
        const spaceIdMap: { [key: string]: string } = {};
        for (const item of plan) {
          if (item.reuseId) { spaceIdMap[item.roomId] = item.reuseId; continue; } // 이미 존재 — 중복 생성 skip
          const res = await apiPost<{ id?: string; space_id?: string }>('/api/spaces', { name: item.name });
          const serverSpaceId = res.id || res.space_id;
          spaceIdMap[item.roomId] = serverSpaceId || item.roomId;
        }

        // 2. floorplan geometry JSON 저장 (§13-1 데이터 모델). rooms 는 space_id 로 링크하고
        //    이름은 doc 에 저장하지 않는다(정본=spaces, 이중 소유 모순 회피 — 렌더 시 space_id→spaces 해석).
        //    devices/템플릿 메타(id·label)는 floorplan doc 에서 제외(placement 는 별도 라우트).
        const floorplanPayload = {
          width: layoutData.width,
          height: layoutData.height,
          points: layoutData.points,
          walls: layoutData.walls,
          doors: layoutData.doors ?? [],
          rooms: layoutData.rooms.map(r => ({
            id: r.id,
            space_id: spaceIdMap[r.id] || r.id,
            corners: r.corners,
          })),
        };
        await apiPut('/api/floorplan', floorplanPayload);

        setStep(5);
      } 
      else if (step === 5) {
        // 세대원 생성 = SDK 직접(authClient.admin.createUser) — status 기본 ACTIVE 면 resident role/group
        // 자동배정(seed assign_on_activation:true)→omnihub:resident 자동전파. 대표 관리자(role==='admin')는
        // 이미 부트스트랩 생성됐으므로 건너뛴다. 설계 §11-13 "추가=신규 아이디만"대로 minimal 생성하고,
        // 상세 5레이어 프로필은 운영 화면 M6(/admin/members)에서 편집한다.
        // 재시도 시 이미 성공한 세대원의 임시 자격을 승계하고(부분 성공분 유실 방지), 그들은 건너뛴다.
        const creds: { name: string; username: string; email: string; password: string }[] = [...createdCreds];
        const doneUsernames = new Set(creds.map((c) => c.username));
        try {
          for (const member of members) {
            if (member.role === 'admin' || !member.username || !member.email) continue;
            if (doneUsernames.has(member.username)) continue; // 이미 생성됨 — 재시도 시 중복 생성 방지
            const password = genTempPassword();
            const created = await authClient.admin.createUser({ username: member.username, email: member.email, name: member.name, password, profileData: {} });
            // Gateway 미러 시드(state:home:profiles) — SearchUsers 는 라이브라 로스터엔 즉시 보이지만 Agent
            // 미러는 PUT write-through 전까지 비어있다. best-effort(실패해도 M6 저장 시 정합).
            await apiPut(`/api/member-profiles/${created.id}`, { profile_data: {} }).catch(() => {});
            creds.push({ name: member.name, username: member.username, email: member.email, password });
            doneUsernames.add(member.username);
          }
          // "완료" 표시용 백엔드 엔드포인트는 없다 — `configured`(GET /api/setup/status)는 admin·address·
          // spaces 데이터 존재로 파생되므로, step1~4 완료로 자동 충족된다(구 /api/setup/complete=phantom 제거).
          setStep(6);
        } finally {
          // 성공·실패 모두 부분 성공분을 화면에 반영(중간 실패 시 이미 생성된 임시 비밀번호 유실 방지).
          setCreatedCreds(creds);
        }
      }
    } catch (err: any) {
      setErrorMsg(err.message);
    } finally {
      setLoading(false);
    }
  };

  const handleBack = () => {
    // Prevent backing into Step 1 (Admin Creation) once it is completed
    if (step > 2 && step < 6) {
      setStep(step - 1);
      setErrorMsg(null);
    }
  };

  const addMember = () => {
    const username = newMemberUsername.trim().toLowerCase();
    if (!newMemberName.trim() || !username) return;
    if (members.some((m) => m.username === username)) return; // 아이디 중복 방지(서버도 409 거부)
    // 이메일은 연락·복구용(v0.17.0) — 미입력 시 가상 생성(username 유일성이 곧 이메일 유일성 보장)
    const email = newMemberEmail.trim() || `${username}@family.local`;
    setMembers([...members, { name: newMemberName.trim(), username, email, role: 'resident' }]);
    setNewMemberName('');
    setNewMemberUsername('');
    setNewMemberEmail('');
  };

  const handleLogin = async () => {
    if (!loginUsername || !loginPassword) {
      setErrorMsg('아이디와 비밀번호를 모두 입력해 주세요.');
      return;
    }
    setLoading(true);
    setErrorMsg(null);
    try {
      // 로그인 = SDK 단일 경로(authClient.login → /idp/auth/login). access token 은 SDK 가 보관하고
      // refresh token 은 httpOnly 쿠키(v0.17.0) — 이후 gateway 호출(api.ts=fetchWithStepUp)·admin 작업이 공유.
      const res = await authClient.login({ username: loginUsername, passwordHash: loginPassword });
      // MFA 챌린지(mfaRequired/mfaSetupRequired)면 세션 미확립 — setup 마법사는 MFA 검증 UI 미구현이라
      // 본 로그인(/login)으로 안내한다(부트스트랩 직후 관리자는 MFA 미설정이라 평시 미발생).
      if (!('accessToken' in res)) {
        throw new Error('이 계정은 추가 인증(MFA)이 필요합니다. 로그인 화면에서 진행해 주세요.');
      }
      setAuthed(true);

      const recoveredUsername = res.user?.username || loginUsername.trim().toLowerCase();
      const recoveredName = res.user?.name || recoveredUsername || '관리자';
      const recoveredEmail = res.user?.email || '';
      localStorage.setItem('admin_username', recoveredUsername);
      localStorage.setItem('admin_name', recoveredName);
      if (recoveredEmail) localStorage.setItem('admin_email', recoveredEmail);
      setMembers([{ name: `${recoveredName} (나)`, username: recoveredUsername, email: recoveredEmail, role: 'admin' }]);

      setStep(3);
    } catch (err: any) {
      setErrorMsg(err.message || '로그인에 실패했습니다. 아이디와 비밀번호를 확인해 주세요.');
    } finally {
      setLoading(false);
    }
  };

  const removeMember = (index: number) => {
    setMembers(members.filter((_, i) => i !== index));
  };

  const getStepTitle = () => {
    switch (step) {
      case 1: return '관리자 계정 생성';
      case 2: return '인증 완료 및 로그인';
      case 3: return '세대 정보 구성';
      case 4: return '공간 초기 등록 (2D 도면 구성)';
      case 5: return '세대원 초기 구성';
      case 6: return '설정 완료!';
      default: return '';
    }
  };

  return (
    <div className={`setup-container ${step === 4 ? 'wide' : ''}`}>
      <div className="setup-header">
        <h2>스마트홈 초기 설정 마법사</h2>
        <p>{getStepTitle()}</p>
        <div className="progress-bar-container">
          <div className="progress-bar" style={{ width: `${(step / 6) * 100}%` }} />
        </div>
      </div>

      {errorMsg && (
        <div style={{ color: 'var(--error)', background: 'rgba(239,68,68,0.1)', padding: '10px 16px', borderRadius: '10px', fontSize: '0.85rem', border: '1px solid rgba(239,68,68,0.2)' }}>
          ⚠️ {errorMsg}
        </div>
      )}

      {noticeMsg && (
        <div style={{ color: 'var(--warning, #b45309)', background: 'rgba(245,158,11,0.1)', padding: '10px 16px', borderRadius: '10px', fontSize: '0.85rem', border: '1px solid rgba(245,158,11,0.25)' }}>
          ℹ️ {noticeMsg}
        </div>
      )}

      <div className="step-content">
        {step === 1 && (
          <div>
            <div className="form-group">
              <label>로그인 아이디</label>
              <input type="text" className="form-input" autoComplete="username" value={adminUsername} onChange={(e) => setAdminUsername(e.target.value)} placeholder="gildong (3–30자, 소문자·숫자·._-)" />
            </div>
            <div className="form-group">
              <label>표시 이름 (닉네임)</label>
              <input type="text" className="form-input" value={adminName} onChange={(e) => setAdminName(e.target.value)} placeholder="관리자" />
            </div>
            <div className="form-group">
              <label>이메일 주소 (연락·복구용)</label>
              <input type="email" className="form-input" value={adminEmail} onChange={(e) => setAdminEmail(e.target.value)} placeholder="admin@example.com" />
            </div>
            <div className="form-group">
              <label>비밀번호</label>
              <input type="password" className="form-input" value={adminPassword} onChange={(e) => setAdminPassword(e.target.value)} placeholder="••••••••" />
            </div>
            <div className="form-group">
              <label>비밀번호 확인</label>
              <input type="password" className="form-input" value={adminPasswordConfirm} onChange={(e) => setAdminPasswordConfirm(e.target.value)} placeholder="••••••••" />
            </div>
          </div>
        )}

        {step === 2 && (
          <div>
            {authed ? (
              <div className="success-screen">
                <span className="success-icon">🔑</span>
                <p style={{ lineHeight: '1.6', fontSize: '0.9rem' }}>
                  현재 기기에 관리자 인증 세션이 보존되어 있습니다.<br />
                  아래 [다음 단계]를 눌러 설정을 계속 진행해 주세요.
                </p>
              </div>
            ) : (
              <div>
                <p style={{ fontSize: '0.85rem', color: 'var(--text-dim)', marginBottom: '16px', lineHeight: '1.5' }}>
                  현재 기기에 로그인 세션 토큰이 존재하지 않습니다.<br />
                  이전에 가입했던 관리자 계정 정보로 로그인하여 셋업 권한을 인증해 주세요.
                </p>
                <div className="form-group">
                  <label>관리자 아이디</label>
                  <input type="text" className="form-input" autoComplete="username" value={loginUsername} onChange={(e) => setLoginUsername(e.target.value)} placeholder="gildong" />
                </div>
                <div className="form-group" style={{ marginBottom: '16px' }}>
                  <label>비밀번호</label>
                  <input type="password" className="form-input" value={loginPassword} onChange={(e) => setLoginPassword(e.target.value)} placeholder="••••••••" onKeyDown={(e) => e.key === 'Enter' && handleLogin()} />
                </div>
                <button className="btn btn-primary" onClick={handleLogin} disabled={loading} style={{ width: '100%', justifyContent: 'center' }}>
                  {loading ? '인증 확인 중...' : '로그인 및 세션 인증'}
                </button>
              </div>
            )}
          </div>
        )}

        {step === 3 && (
          <div>
            <div className="form-group">
              <label>세대 이름 (별칭)</label>
              <input type="text" className="form-input" value={householdName} onChange={(e) => setHouseholdName(e.target.value)} placeholder="우리집" />
            </div>
            <div className="form-group">
              <label>도로명 주소 (날씨 및 자동화 정보 연동용)</label>
              <input type="text" className="form-input" value={address} onChange={(e) => setAddress(e.target.value)} placeholder="서울특별시 강남구 테헤란로 123" />
            </div>
            <div className="form-group">
              <label>표준 시간대 (Timezone)</label>
              <select className="form-input" value={timezone} onChange={(e) => setTimezone(e.target.value)} style={{ background: '#100d23' }}>
                <option value="Asia/Seoul">Asia/Seoul (KST)</option>
                <option value="UTC">UTC</option>
              </select>
            </div>
            <div className="form-group">
              <label>기본 언어 (Locale)</label>
              <select className="form-input" value={locale} onChange={(e) => setLocale(e.target.value)} style={{ background: '#100d23' }}>
                <option value="ko">한국어 (ko)</option>
                <option value="en">English (en)</option>
              </select>
            </div>
          </div>
        )}

        {step === 4 && (
          <div className="setup-two-col">
            {/* Left Column: Preset Loader, List of Rooms & Transform Sliders */}
            <div className="setup-col-left">
              <p style={{ fontSize: '0.8rem', color: 'var(--text-dim)', lineHeight: '1.4' }}>
                도면의 방을 클릭하거나 목록에서 선택한 뒤, 가로/세로 슬라이더로 방 크기를 직관적으로 조절해 보세요.
              </p>
              
              <div className="form-group" style={{ marginBottom: '8px' }}>
                <label style={{ fontSize: '0.75rem' }}>템플릿 불러오기</label>
                <div style={{ display: 'flex', gap: '6px', marginTop: '4px', flexWrap: 'wrap' }}>
                  {templates.map(tpl => (
                    <button
                      key={tpl.id}
                      className="btn btn-secondary"
                      style={{ flex: '1 1 auto', padding: '6px 10px', fontSize: '0.72rem', whiteSpace: 'nowrap' }}
                      onClick={() => loadTemplate(tpl.id)}
                    >
                      {tpl.label}
                    </button>
                  ))}
                </div>
              </div>

              <div style={{ display: 'flex', gap: '6px' }}>
                <input type="text" className="form-input" style={{ padding: '8px 12px', fontSize: '0.82rem' }} value={newSpaceName} onChange={(e) => setNewSpaceName(e.target.value)} placeholder="새 방 이름..." onKeyDown={(e) => e.key === 'Enter' && newSpaceName.trim() && handleAddRoom()} />
                <button className="btn btn-secondary" style={{ padding: '8px 12px' }} onClick={() => newSpaceName.trim() && handleAddRoom()}>➕</button>
              </div>

              <div style={{ flex: 1, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: '6px', marginTop: '6px' }}>
                {layoutData.rooms.map(room => (
                  <div
                    key={room.id}
                    onClick={() => setSelectedRoomId(room.id)}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: '6px',
                      background: selectedRoomId === room.id ? 'rgba(168, 85, 247, 0.15)' : 'rgba(255,255,255,0.02)',
                      border: selectedRoomId === room.id ? '1px solid rgba(168, 85, 247, 0.4)' : '1px solid rgba(255,255,255,0.04)',
                      padding: '4px 6px',
                      borderRadius: '8px',
                      cursor: 'pointer',
                      transition: 'all 0.2s'
                    }}
                  >
                    <input
                      type="text"
                      value={room.name}
                      onChange={(e) => handleRenameRoom(room.id, e.target.value)}
                      onClick={(e) => e.stopPropagation()} // Prevent selecting/deselecting room when typing
                      className="form-input"
                      style={{ flex: 1, padding: '2px 6px', fontSize: '0.78rem', background: 'transparent', border: 'none' }}
                    />
                    <button onClick={(e) => { e.stopPropagation(); handleDeleteRoom(room.id); }} style={{ background: 'transparent', border: 'none', color: '#ef4444', cursor: 'pointer', fontSize: '0.85rem' }} title="공간 삭제">🗑️</button>
                  </div>
                ))}
              </div>

              {/* Room transform sliders (Option A) */}
              {selectedRoom && (
                <div style={{ background: 'rgba(168, 85, 247, 0.08)', border: '1px solid rgba(168, 85, 247, 0.2)', padding: '12px', borderRadius: '12px', marginTop: '10px' }}>
                  <label style={{ fontSize: '0.8rem', color: '#c084fc', fontWeight: '700', textTransform: 'none' }}>📐 {selectedRoom.name} 크기 조절</label>
                  
                  <div className="form-group" style={{ margin: '8px 0 0 0', display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: '0.75rem', color: 'var(--text-dim)' }}>
                      <span>가로 폭</span>
                      <span style={{ color: '#fff', fontWeight: 'bold' }}>{selectedRoomDimensions.width.toFixed(1)}m</span>
                    </div>
                    <input
                      type="range"
                      min="1.5"
                      max="8.0"
                      step="0.5"
                      value={selectedRoomDimensions.width}
                      onChange={(e) => handleResizeRoom(selectedRoom.id, 'width', parseFloat(e.target.value))}
                      style={{ width: '100%', accentColor: '#a855f7', cursor: 'pointer' }}
                    />
                  </div>

                  <div className="form-group" style={{ margin: '8px 0 0 0', display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: '0.75rem', color: 'var(--text-dim)' }}>
                      <span>세로 폭</span>
                      <span style={{ color: '#fff', fontWeight: 'bold' }}>{selectedRoomDimensions.height.toFixed(1)}m</span>
                    </div>
                    <input
                      type="range"
                      min="1.5"
                      max="8.0"
                      step="0.5"
                      value={selectedRoomDimensions.height}
                      onChange={(e) => handleResizeRoom(selectedRoom.id, 'height', parseFloat(e.target.value))}
                      style={{ width: '100%', accentColor: '#a855f7', cursor: 'pointer' }}
                    />
                  </div>
                </div>
              )}
            </div>

            {/* Right Column: Interactive SVG 2D Canvas */}
            <div className="setup-col-right" onClick={() => setSelectedRoomId(null)}>
              <svg
                ref={svgRef}
                className="setup-canvas-svg"
              >
                {/* Grid Lines */}
                {Array.from({ length: 20 }).map((_, i) => (
                  <line key={`h-${i}`} x1="0" y1={i * 20} x2="650" y2={i * 20} stroke="rgba(255,255,255,0.015)" strokeWidth="1" />
                ))}
                {Array.from({ length: 30 }).map((_, i) => (
                  <line key={`v-${i}`} x1={i * 20} y1="0" x2={i * 20} y2="380" stroke="rgba(255,255,255,0.015)" strokeWidth="1" />
                ))}

                {/* Rooms Polygons */}
                {layoutData.rooms.map(room => {
                  const pointsStr = room.corners
                    .map(pid => layoutData.points[pid])
                    .filter(Boolean)
                    .map(p => `${mToPxX(p.x)},${mToPxY(p.y)}`)
                    .join(' ');
                  
                  const xs = room.corners.map(pid => layoutData.points[pid]?.x).filter(x => x !== undefined);
                  const ys = room.corners.map(pid => layoutData.points[pid]?.y).filter(y => y !== undefined);
                  if (xs.length === 0 || ys.length === 0) return null;
                  
                  const cx = mToPxX((Math.min(...xs) + Math.max(...xs)) / 2);
                  const cy = mToPxY((Math.min(...ys) + Math.max(...ys)) / 2);
                  const isSelected = selectedRoomId === room.id;

                  return (
                    <g key={room.id} onClick={(e) => { e.stopPropagation(); setSelectedRoomId(room.id); }} style={{ cursor: 'pointer' }}>
                      <polygon
                        points={pointsStr}
                        style={{
                          fill: isSelected ? 'rgba(168, 85, 247, 0.2)' : 'rgba(168, 85, 247, 0.06)',
                          stroke: isSelected ? '#a855f7' : 'rgba(168, 85, 247, 0.4)',
                          strokeWidth: isSelected ? '4.5px' : '3px',
                          strokeLinejoin: 'round',
                          transition: 'all 0.2s',
                          filter: isSelected ? 'drop-shadow(0 0 8px rgba(168, 85, 247, 0.4))' : 'none'
                        }}
                      />
                      <text x={cx} y={cy} textAnchor="middle" style={{ fill: isSelected ? '#fff' : 'rgba(255,255,255,0.6)', fontSize: '11px', fontWeight: isSelected ? '700' : '600', pointerEvents: 'none', transition: 'all 0.2s' }}>{room.name}</text>
                    </g>
                  );
                })}

                {/* Point handles removed in setup wizard to prevent confusion */}
              </svg>
            </div>
          </div>
        )}

        {step === 5 && (
          <div>
            <p style={{ fontSize: '0.85rem', color: 'var(--text-dim)', marginBottom: '12px' }}>
              함께 생활하는 세대원(가족) 프로필을 미리 구성해 둡니다. (선택사항)
            </p>
            <div style={{ display: 'flex', gap: '8px', marginBottom: '12px' }}>
              <input type="text" className="form-input" style={{ flex: 1 }} value={newMemberName} onChange={(e) => setNewMemberName(e.target.value)} placeholder="이름" onKeyDown={(e) => e.key === 'Enter' && addMember()} />
              <input type="text" className="form-input" style={{ flex: 1 }} value={newMemberUsername} onChange={(e) => setNewMemberUsername(e.target.value)} placeholder="로그인 아이디" onKeyDown={(e) => e.key === 'Enter' && addMember()} />
              <input type="email" className="form-input" style={{ flex: 1.5 }} value={newMemberEmail} onChange={(e) => setNewMemberEmail(e.target.value)} placeholder="이메일 (미입력 시 가상 생성)" onKeyDown={(e) => e.key === 'Enter' && addMember()} />
              <button className="btn btn-secondary" onClick={addMember} style={{ whiteSpace: 'nowrap' }}>등록</button>
            </div>
            <div className="spaces-list">
              {members.map((member, idx) => {
                const isAdmin = member.role === 'admin';
                return (
                  <div
                    key={idx}
                    className="space-tag"
                    style={{
                      borderColor: isAdmin ? 'rgba(168, 85, 247, 0.3)' : 'rgba(6, 182, 212, 0.3)',
                      color: isAdmin ? '#d8b4fe' : '#a5f3fc',
                      background: isAdmin ? 'rgba(168, 85, 247, 0.1)' : 'rgba(6, 182, 212, 0.1)',
                      display: 'flex',
                      alignItems: 'center',
                      gap: '8px'
                    }}
                  >
                    <span>
                      {member.name} {isAdmin ? '(대표 관리자)' : '(거주자)'}
                      <span style={{ fontSize: '0.75rem', color: 'var(--text-dim)', marginLeft: '6px' }}>({member.username}{member.email ? ` · ${member.email}` : ''})</span>
                    </span>
                    {!isAdmin && <button onClick={(e) => { e.stopPropagation(); removeMember(idx); }} style={{ marginLeft: '4px' }}>×</button>}
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {step === 6 && (
          <div className="success-screen">
            <span className="success-icon">🎉</span>
            <h3 style={{ fontSize: '1.2rem', fontWeight: '700' }}>스마트홈 초기 구성 완료!</h3>
            <p style={{ lineHeight: '1.6', fontSize: '0.9rem', color: 'var(--text-dim)' }}>
              모든 기본 설정이 마무리되었습니다.<br />
              이제 OmniHub 대시보드로 이동하여 기기 연동과 자연어 AI 대화 제어를 시작해 보세요.
            </p>
            {/* PIN 등록 안내(§450·§11-7) — PIN 은 월패드 chat·민감정보 해제용이고 본인만 설정 가능(관리자 대리
                불가)이라, 관리자 본인 포함 전원이 각자 self-register 해야 한다. 마법사는 안내만(인라인 등록 없음). */}
            <div className="setup-pin-note">
              🔑 <b>PIN 등록 안내</b> — 월패드에서 <b>대화(chat)·민감정보 잠금해제</b>를 사용하려면 PIN이 필요합니다.
              보안상 본인만 설정할 수 있으므로(관리자가 대신 설정 불가), <b>관리자 본인을 포함한 모든 세대원이 각자
              로그인 후 [프로필 &gt; 계정·보안]에서 PIN을 직접 등록</b>해 주세요.
            </div>
            {createdCreds.length > 0 && (
              <div className="setup-creds">
                <p className="setup-creds-note">아래 세대원 로그인 아이디·임시 비밀번호를 가족에게 직접 전달하세요. 본인이 로그인 후 <b>프로필 &gt; 계정·보안</b>에서 비밀번호 변경·PIN 등록을 합니다. (이 화면을 벗어나면 다시 볼 수 없습니다.)</p>
                <ul>
                  {createdCreds.map((c) => (
                    <li key={c.username}><b>{c.name}</b> · 아이디 <code>{c.username}</code> · 임시 비밀번호 <code>{c.password}</code></li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        )}
      </div>

      <div className="setup-footer">
        {step > 2 && step < 6 ? (
          <button className="btn btn-secondary" onClick={handleBack} disabled={loading}>
            이전
          </button>
        ) : <div />}
        
        {step < 6 ? (
          <button className="btn btn-primary" onClick={handleNext} disabled={loading || (step === 2 && !authed)}>
            {loading ? '처리 중...' : '다음 단계'}
          </button>
        ) : (
          <button className="btn btn-primary" onClick={() => window.location.href = '/'} style={{ width: '100%', justifyContent: 'center' }}>
            스마트홈 시작하기
          </button>
        )}
      </div>

    </div>
  );
}

