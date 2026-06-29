import React, { useState, useEffect, useRef, useMemo } from 'react';
import './setup.css';
import { addRoom, renameRoom, deleteRoom, resizeRoom, roomDimensions } from './floorplanOps';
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


const GW_HTTP = ''; // Empty string to use relative paths so that the Vite dev proxy is triggered

export function SetupWizard() {
  const [step, setStep] = useState(1);
  const [loading, setLoading] = useState(true); // Start as loading to check status first
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  // Step 1: Admin account
  const [adminEmail, setAdminEmail] = useState('');
  const [adminUsername, setAdminUsername] = useState('');
  const [adminPassword, setAdminPassword] = useState('');
  const [adminPasswordConfirm, setAdminPasswordConfirm] = useState('');

  // Step 2: Login / Session / Resume
  const [token, setToken] = useState<string | null>(localStorage.getItem('omnihub_token'));
  const [loginEmail, setLoginEmail] = useState('');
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

  interface MemberProfile {
    name: string;
    role: string;
    email?: string;             // Member's login email (required by aib-auth)
    profileData?: {
      gender?: string;
      ageGroup?: string;
      height?: string;
      weight?: string;
      preferredTemp?: string;
      preferredLight?: string;
      healthConditions?: string;
      messengerId?: string;
      messengerType?: 'telegram' | 'discord' | ''; // Added messengerType (telegram or discord)
      assignedSpaceId?: string; // Assigned space ("my room" mapping)
      relationship?: string;    // Relationship to household head (self/spouse/child/etc.)
      callSign?: string;        // Name/Title the agent will use to address this person
    };
  }

  // Step 5: Family Members (Default to including the registered Admin)
  const [members, setMembers] = useState<MemberProfile[]>(() => {
    const savedAdmin = localStorage.getItem('admin_username') || '관리자';
    const savedEmail = localStorage.getItem('admin_email') || 'admin@example.com';
    return [{ name: `${savedAdmin} (나)`, email: savedEmail, role: 'admin', profileData: { relationship: 'self', callSign: '세대주' } }];
  });
  const [newMemberName, setNewMemberName] = useState('');
  const [newMemberEmail, setNewMemberEmail] = useState('');
  const [newMemberRole, setNewMemberRole] = useState('resident');

  // Modal states for editing a member's 5-layer profile
  const [editingMemberIdx, setEditingMemberIdx] = useState<number | null>(null);
  const [editGender, setEditGender] = useState('');
  const [editAgeGroup, setEditAgeGroup] = useState('adult');
  const [editHeight, setEditHeight] = useState('');
  const [editWeight, setEditWeight] = useState('');
  const [editTemp, setEditTemp] = useState('22');
  const [editLight, setEditLight] = useState('70');
  const [editHealth, setEditHealth] = useState('');
  const [editMessengerId, setEditMessengerId] = useState('');
  const [editMessengerType, setEditMessengerType] = useState<'telegram' | 'discord' | ''>('telegram');
  const [editSpaceId, setEditSpaceId] = useState('');
  const [editRelationship, setEditRelationship] = useState('self');
  const [editCallSign, setEditCallSign] = useState('');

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

  const openProfileEditor = (idx: number) => {
    const member = members[idx];
    if (!member) return;
    setEditingMemberIdx(idx);
    setEditGender(member.profileData?.gender || 'male');
    setEditAgeGroup(member.profileData?.ageGroup || 'adult');
    setEditHeight(member.profileData?.height || '');
    setEditWeight(member.profileData?.weight || '');
    setEditTemp(member.profileData?.preferredTemp || '22');
    setEditLight(member.profileData?.preferredLight || '70');
    setEditHealth(member.profileData?.healthConditions || '');
    setEditMessengerId(member.profileData?.messengerId || '');
    setEditMessengerType(member.profileData?.messengerType || 'telegram');
    setEditSpaceId(member.profileData?.assignedSpaceId || '');
    setEditRelationship(member.profileData?.relationship || 'self');
    setEditCallSign(member.profileData?.callSign || '');
  };

  const saveProfileData = () => {
    if (editingMemberIdx === null) return;
    setMembers(prev => prev.map((m, idx) => {
      if (idx !== editingMemberIdx) return m;
      return {
        ...m,
        profileData: {
          gender: editGender,
          ageGroup: editAgeGroup,
          height: editHeight,
          weight: editWeight,
          preferredTemp: editTemp,
          preferredLight: editLight,
          healthConditions: editHealth,
          messengerId: editMessengerId,
          messengerType: editMessengerType,
          assignedSpaceId: editSpaceId,
          relationship: editRelationship,
          callSign: editCallSign
        }
      };
    }));
    setEditingMemberIdx(null);
  };

  // Detect setup status on mount
  useEffect(() => {
    const checkSetupStatus = async () => {
      try {
        const headers: HeadersInit = {};
        const savedToken = localStorage.getItem('omnihub_token') || token;
        if (savedToken) {
          headers['Authorization'] = `Bearer ${savedToken}`;
        }
        
        const res = await fetch(`${GW_HTTP}/api/setup/status`, { headers })
          .then(r => r.json())
          .catch(() => null);
        
        if (!res) {
          setLoading(false);
          return;
        }

        if (res.configured) {
          window.location.href = '/';
          return;
        }

        const missing = res.missing || [];
        const hasToken = !!savedToken;

        if (missing.includes('admin')) {
          setStep(1);
        } else if (!hasToken) {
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
  }, [token]);

  // Helper: API calls with fallback for standalone/local development
  const request = async (path: string, method: string, body: object, authToken?: string) => {
    try {
      const headers: HeadersInit = { 'Content-Type': 'application/json' };
      const activeToken = authToken || token || localStorage.getItem('omnihub_token') || undefined;
      if (activeToken) {
        headers['Authorization'] = `Bearer ${activeToken}`;
      }
      const res = await fetch(`${GW_HTTP}${path}`, {
        method,
        headers,
        body: JSON.stringify(body)
      });
      if (!res.ok) {
        const errText = await res.text().catch(() => '');
        let errMsg = errText;
        try {
          const errJSON = JSON.parse(errText);
          if (errJSON.message) errMsg = errJSON.message;
        } catch {
          // Keep plain text error if not JSON
        }
        throw new Error(errMsg || `API Error ${res.status}: ${res.statusText}`);
      }
      return await res.json().catch(() => ({}));
    } catch (err: any) {
      console.error(`[API Error] Failed calling ${path}:`, err.message);
      throw err;
    }
  };

  const handleNext = async () => {
    setErrorMsg(null);
    setLoading(true);

    try {
      if (step === 1) {
        if (!adminEmail || !adminUsername || !adminPassword) {
          throw new Error('모든 필드를 입력해 주세요.');
        }
        if (adminPassword !== adminPasswordConfirm) {
          throw new Error('비밀번호가 일치하지 않습니다.');
        }

        const res = await request('/api/setup/admin', 'POST', {
          email: adminEmail,
          username: adminUsername,
          password: adminPassword
        });
        
        const newToken = res.token || res.access_token || res.accessToken || '';
        if (!newToken) {
          throw new Error('백엔드로부터 인증 토큰을 발급받지 못했습니다.');
        }
        
        setToken(newToken);
        localStorage.setItem('omnihub_token', newToken);
        localStorage.setItem('admin_username', adminUsername);
        localStorage.setItem('admin_email', adminEmail);
        setMembers([{ name: `${adminUsername} (나)`, email: adminEmail, role: 'admin', profileData: { relationship: 'self', callSign: '세대주' } }]);
        setStep(2);
      } 
      else if (step === 2) {
        setStep(3);
      } 
      else if (step === 3) {
        if (!householdName || !address) {
          throw new Error('세대 이름과 주소를 입력해 주세요.');
        }
        await request('/api/household', 'PUT', {
          household_name: householdName,
          address,
          timezone,
          locale
        }, token || undefined);

        setStep(4);
      } 
      else if (step === 4) {
        if (layoutData.rooms.length === 0) {
          throw new Error('최소 하나 이상의 공간을 등록해야 합니다.');
        }
        
        // 1. Save standard spaces to backend & build ID mapping
        const spaceIdMap: { [key: string]: string } = {};
        for (const room of layoutData.rooms) {
          const roomName = room.name || (room as any).default_name || room.id;
          const res = await request('/api/spaces', 'POST', { name: roomName }, token || undefined);
          const serverSpaceId = res.id || res.space_id;
          if (serverSpaceId) {
            spaceIdMap[room.id] = serverSpaceId;
          } else {
            spaceIdMap[room.id] = room.id;
          }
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
        await request('/api/floorplan', 'PUT', floorplanPayload, token || undefined);

        setStep(5);
      } 
      else if (step === 5) {
        for (const member of members) {
          await request('/api/member-profiles', 'POST', {
            name: member.name,
            role: member.role
          }, token || undefined);
        }
        await request('/api/setup/complete', 'POST', {}, token || undefined);
        setStep(6);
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
    if (newMemberName.trim()) {
      const email = newMemberEmail.trim() || `${newMemberName.trim().replace(/\s+/g, '').toLowerCase()}-${Date.now()}@family.local`;
      setMembers([...members, { name: newMemberName.trim(), email, role: newMemberRole }]);
      setNewMemberName('');
      setNewMemberEmail('');
    }
  };

  const handleLogin = async () => {
    if (!loginEmail || !loginPassword) {
      setErrorMsg('이메일과 비밀번호를 모두 입력해 주세요.');
      return;
    }
    setLoading(true);
    setErrorMsg(null);
    try {
      const res = await request('/idp/auth/login', 'POST', {
        email: loginEmail,
        password: loginPassword
      });
      console.log('[Login API Response]', res);
      
      const newToken = res.accessToken || res.token || res.access_token || '';
      if (!newToken) {
        throw new Error(`인증에 성공했으나 토큰을 수령하지 못했습니다. (Response keys: ${Object.keys(res).join(', ')})`);
      }
      setToken(newToken);
      localStorage.setItem('omnihub_token', newToken);
      localStorage.setItem('admin_email', loginEmail);
      
      const recoveredName = res.username || res.name || loginEmail.split('@')[0] || '관리자';
      localStorage.setItem('admin_username', recoveredName);
      setMembers([{ name: `${recoveredName} (나)`, email: loginEmail, role: 'admin', profileData: { relationship: 'self', callSign: '세대주' } }]);
      
      setStep(3);
    } catch (err: any) {
      setErrorMsg(err.message || '로그인에 실패했습니다. 이메일과 비밀번호를 확인해 주세요.');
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

      <div className="step-content">
        {step === 1 && (
          <div>
            <div className="form-group">
              <label>이메일 주소</label>
              <input type="email" className="form-input" value={adminEmail} onChange={(e) => setAdminEmail(e.target.value)} placeholder="admin@example.com" />
            </div>
            <div className="form-group">
              <label>사용자 이름 (닉네임)</label>
              <input type="text" className="form-input" value={adminUsername} onChange={(e) => setAdminUsername(e.target.value)} placeholder="관리자" />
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
            {token ? (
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
                  <label>관리자 이메일</label>
                  <input type="email" className="form-input" value={loginEmail} onChange={(e) => setLoginEmail(e.target.value)} placeholder="admin@example.com" />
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
              <input type="email" className="form-input" style={{ flex: 1.5 }} value={newMemberEmail} onChange={(e) => setNewMemberEmail(e.target.value)} placeholder="이메일 (미입력 시 가상 생성)" onKeyDown={(e) => e.key === 'Enter' && addMember()} />
              <select className="form-input" value={newMemberRole} onChange={(e) => setNewMemberRole(e.target.value)} style={{ maxWidth: '120px', background: '#100d23' }}>
                <option value="resident">거주자</option>
                <option value="caregiver">돌봄보호자</option>
              </select>
              <button className="btn btn-secondary" onClick={addMember} style={{ whiteSpace: 'nowrap' }}>등록</button>
            </div>
            <div className="spaces-list">
              {members.map((member, idx) => {
                const isAdmin = member.role === 'admin';
                const hasProfile = !!member.profileData;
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
                      {member.name} {isAdmin ? '(대표 관리자)' : `(${member.role === 'resident' ? '거주자' : '보호자'})`}
                      <span style={{ fontSize: '0.75rem', color: 'var(--text-dim)', marginLeft: '6px' }}>({member.email})</span>
                      {hasProfile && <span style={{ fontSize: '0.7rem', marginLeft: '6px', color: '#10b981' }}>✓ 프로필 설정됨</span>}
                    </span>
                    <button
                      onClick={(e) => { e.stopPropagation(); openProfileEditor(idx); }}
                      style={{ background: 'transparent', border: 'none', color: '#a855f7', cursor: 'pointer', fontSize: '0.8rem', fontWeight: 'bold' }}
                      title="세부 프로필 설정"
                    >
                      ⚙️ 프로필
                    </button>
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
          <button className="btn btn-primary" onClick={handleNext} disabled={loading || (step === 2 && !token)}>
            {loading ? '처리 중...' : '다음 단계'}
          </button>
        ) : (
          <button className="btn btn-primary" onClick={() => window.location.href = '/'} style={{ width: '100%', justifyContent: 'center' }}>
            스마트홈 시작하기
          </button>
        )}
      </div>

      {/* 5-Layer Member Profile Editor Modal */}
      {editingMemberIdx !== null && (
        <div className="modal-backdrop" onClick={() => setEditingMemberIdx(null)}>
          <div className="modal-content" onClick={(e) => e.stopPropagation()}>
            <div className="modal-header">
              <h3>👤 {members[editingMemberIdx]?.name} 프로필 구성</h3>
              <button className="modal-close-btn" onClick={() => setEditingMemberIdx(null)}>×</button>
            </div>

            <div className="form-grid-2">
              <div className="form-group">
                <label>세대주와의 관계</label>
                <select className="form-input" value={editRelationship} onChange={(e) => setEditRelationship(e.target.value)} style={{ background: '#100d23' }}>
                  <option value="self">본인 (세대주)</option>
                  <option value="spouse">배우자</option>
                  <option value="father">부 (아버님)</option>
                  <option value="mother">모 (어머님)</option>
                  <option value="child">자녀</option>
                  <option value="other">기타</option>
                </select>
              </div>
              <div className="form-group">
                <label>에이전트 호칭 (예: 아빠, 첫째)</label>
                <input type="text" className="form-input" value={editCallSign} onChange={(e) => setEditCallSign(e.target.value)} placeholder="예: 아빠" />
              </div>
            </div>

            <div className="form-group">
              <label>전용 주거 공간 ("내 방" 제어 매핑)</label>
              <select className="form-input" value={editSpaceId} onChange={(e) => setEditSpaceId(e.target.value)} style={{ background: '#100d23' }}>
                <option value="">지정 안 함</option>
                {layoutData.rooms.map(room => (
                  <option key={room.id} value={room.id}>{room.name}</option>
                ))}
              </select>
            </div>
            
            <div className="form-grid-2">
              <div className="form-group">
                <label>성별</label>
                <select className="form-input" value={editGender} onChange={(e) => setEditGender(e.target.value)} style={{ background: '#100d23' }}>
                  <option value="male">남성</option>
                  <option value="female">여성</option>
                  <option value="other">기타 / 미선택</option>
                </select>
              </div>
              <div className="form-group">
                <label>연령대</label>
                <select className="form-input" value={editAgeGroup} onChange={(e) => setEditAgeGroup(e.target.value)} style={{ background: '#100d23' }}>
                  <option value="child">아동 (13세 미만)</option>
                  <option value="youth">청소년 (13~18세)</option>
                  <option value="adult">성인 (19~64세)</option>
                  <option value="senior">고령자 (65세 이상)</option>
                </select>
              </div>
            </div>

            <div className="form-grid-2">
              <div className="form-group">
                <label>신장 (cm)</label>
                <input type="number" className="form-input" value={editHeight} onChange={(e) => setEditHeight(e.target.value)} placeholder="예: 175" />
              </div>
              <div className="form-group">
                <label>체중 (kg)</label>
                <input type="number" className="form-input" value={editWeight} onChange={(e) => setEditWeight(e.target.value)} placeholder="예: 70" />
              </div>
            </div>

            <div className="form-grid-2">
              <div className="form-group">
                <label>선호 온도 (°C)</label>
                <input type="number" className="form-input" value={editTemp} onChange={(e) => setEditTemp(e.target.value)} placeholder="22" />
              </div>
              <div className="form-group">
                <label>선호 조도 (%)</label>
                <input type="number" className="form-input" value={editLight} onChange={(e) => setEditLight(e.target.value)} placeholder="70" />
              </div>
            </div>

            <div className="form-grid-2">
              <div className="form-group">
                <label>메신저 플랫폼</label>
                <select className="form-input" value={editMessengerType} onChange={(e) => setEditMessengerType(e.target.value as any)} style={{ background: '#100d23' }}>
                  <option value="telegram">텔레그램 (Telegram)</option>
                  <option value="discord">디스코드 (Discord)</option>
                </select>
              </div>
              <div className="form-group">
                <label>메신저 식별 ID (Username / Chat ID)</label>
                <input type="text" className="form-input" value={editMessengerId} onChange={(e) => setEditMessengerId(e.target.value)} placeholder="예: chat_id 또는 사용자명 (선택사항)" />
              </div>
            </div>

            <div className="form-group">
              <label>기저질환 / 알레르기 (건강안전 정보)</label>
              <textarea className="form-input" value={editHealth} onChange={(e) => setEditHealth(e.target.value)} placeholder="예: 꽃가루 알레르기, 고혈압 등 (선택사항)" style={{ height: '70px', resize: 'none', fontFamily: 'inherit' }} />
            </div>

            <div style={{ display: 'flex', gap: '10px', marginTop: '10px' }}>
              <button className="btn btn-secondary" style={{ flex: 1, justifyContent: 'center' }} onClick={() => setEditingMemberIdx(null)}>취소</button>
              <button className="btn btn-primary" style={{ flex: 1, justifyContent: 'center' }} onClick={saveProfileData}>저장하기</button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

