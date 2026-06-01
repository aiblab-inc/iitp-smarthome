# 🔬 AIBLab Zero-Trust Sandbox Starter Kit

본 개발자 샌드박스는 **AIBLab 인증 엔진(auth-server)**과 **API 게이트웨이(Tyk Gateway)**만 가볍게 컨테이너로 구동하고, 개발자가 로컬 호스트 PC에서 각자의 프론트엔드(SDK 사용) 및 백엔드 서비스를 자유롭게 구현 및 연동해 볼 수 있도록 설계된 **경량형 연동 샌드박스**입니다.

---

## 🏗️ 시스템 아키텍처 개요

```
       [ 개발자 호스트 PC ]
  ┌────────────────────────────────────────────────────────┐
  │  ┌───────────────────────┐    ┌─────────────────────┐  │
  │  │  프론트엔드 (React 등)  │    │  백엔드 API (4000)   │  │
  │  │  SDK 사용 (포트 5173)  │    │  (Spring, Express)  │  │
  │  └───────────────────────┘    └─────────────────────┘  │
  │              │                            ▲            │
  │        (API 요청 /api)                    │ (L7 라우팅)│
  │              ▼                            │            │
  │   ┌───────────────────────────────────────┼────────┐   │
  │   │  도커 컴포즈 (개발자 샌드박스)         │        │   │
  │   │                                       │        │   │
  │   │   ┌───────────────────┐               │        │   │
  │   │   │ Tyk Gateway (8080)│───────────────┘        │   │
  │   │   └─────────┬─────────┘                        │   │
  │   │             │ (토큰 검증 및 라우팅)             │   │
  │   │             ▼                                  │   │
  │   │   ┌───────────────────┐                        │   │
  │   │   │  auth-server (3000) │                        │   │
  │   │   └───────────────────┘                        │   │
  │   └────────────────────────────────────────────────┘   │
  └────────────────────────────────────────────────────────┘
```

---

## 🚀 1. 빠른 시작 (Onboarding)

### ① 개발용 로컬 인프라 구동
샌드박스 내 환경(볼륨 생성, RSA 256 비대칭 키쌍 생성, 컨테이너 빌드)을 자동으로 구성하고 기동하는 온보딩 스크립트를 기동합니다.

```bash
# 샌드박스 가동 스크립트 실행
./setup.sh
```

### ② 인프라 정상 구동 확인
정상적으로 기동이 완료되면 다음 엔드포인트들을 사용할 수 있습니다.

*   **API Gateway (Tyk) 진입점**: `http://localhost:8080` (모든 외부 요청의 단일 통로)
*   **공개키 JWKS 조회**: `http://localhost:8080/api/auth/.well-known/jwks.json` (백엔드 토큰 검증용 공개키 목록)
*   **인증 상태 진입점**: `http://localhost:8080/api/auth/login` (인증 처리용)

---

## 💻 2. 프론트엔드 연동 지침 (Client SDK)

프론트엔드 개발자는 `@aiblab/auth-browser-sdk`를 이용하여 쉽게 인증을 연동할 수 있습니다. 

### ① SDK 초기화
게이트웨이 대문 포트(`http://localhost:8080`)를 엔드포인트로 설정하여 인증 객체를 생성합니다.

```typescript
import { AuthClient } from '@aiblab/auth-browser-sdk';

const authClient = new AuthClient({
  gatewayUrl: 'http://localhost:8080', // 모든 인증 및 비인증 통신이 이곳을 경유합니다.
});
```

### ② 일반 이메일/비밀번호 로그인
```typescript
try {
  const result = await authClient.login('user@example.com', 'SecurePassword123');
  console.log('로그인 성공! 신규 토큰:', result.accessToken);
} catch (error) {
  console.error('로그인 실패:', error);
}
```

---

## ⚙️ 3. 백엔드 서비스 연동 지침 (Microservices)

로컬에서 개발 중인 백엔드 서비스(예: 포트 `4000`에서 가동 중인 Spring Boot, Express 등)를 제로 트러스트 게이트웨이에 등록하고 연동하는 방법입니다.

### ① API 게이트웨이 라우팅 경로 등록
게이트웨이가 특정 URL 패스 요청을 개발자의 로컬 서비스로 전달할 수 있도록 설정 파일에 등록합니다.
로컬 연동을 원하는 경우 `tyk/apps/` 디렉토리에 명세 JSON 설정 파일을 추가로 작성하여 등록하시면 됩니다.

*   **예시 설정 구조 (e.g., `tyk/apps/my-service.json`)**:
    *   `listen_path`: 외부에서 인입될 API 진입 경로 (`/api/v1/my-service`)
    *   `target_url`: 백엔드로 포워딩할 개발자 로컬 백엔드 서버 주소 (`http://host.docker.internal:4000/api/v1/my-service`)
    *   `enable_jwt`: `true` (Tyk 게이트웨이가 인입 시 JWT를 의무적으로 검증 및 헤더 추출하도록 지시)

```json
  "proxy": {
    "listen_path": "/api/v1/my-service",
    "target_url": "http://host.docker.internal:4000/api/v1/my-service",
    "strip_listen_path": true
  }
```

### ② JWT 토큰 검증 (RS256 공개키 연동)
백엔드 마이크로서비스는 보안 강화를 위해, 게이트웨이가 주입한 서명 키를 바탕으로 자체 인증키 확인 단계를 구성할 수 있습니다. 

*   **JWKS 주소**: `http://localhost:8080/api/auth/.well-known/jwks.json`
*   서버 실행 시 비대칭키 공개키 목록(JWKS)을 실시간 다운로드하여 토큰의 무결성 서명(`RS256`)을 교차 검증합니다.

### ③ 제로 트러스트 주입 헤더 추출 및 신원 식별
Tyk API Gateway는 인입 즉시 브라우저가 보낸 위조 헤더(`X-User-*`)들을 물리적으로 소거하며, 검증된 JWT Claim 속의 사용자 신원 메타데이터를 **위조 불가능한 HTTP 헤더로 가공하여 백엔드로 안전하게 주입**합니다.

따라서 백엔드 개발자는 복잡한 JWT 파싱 로직 없이 아래의 HTTP 헤더 값을 바로 읽어 사용자 처리를 진행하면 됩니다.

*   `X-User-Id` (사용자 고유 식별자 UUID)
*   `X-User-Email` (사용자 이메일)
*   `X-User-Role` (사용자 권한 등급: `SYSTEM_ADMIN` / `USER`)

#### Express (NodeJS) 백엔드 연동 예시:
```typescript
import express from 'express';

const app = express();
const PORT = 4000;

app.get('/api/v1/my-service/data', (req, res) => {
  // Tyk Gateway에 의해 최종 신원 주입 완료된 안전한 보안 헤더 바로 읽기
  const userId = req.headers['x-user-id'];
  const userEmail = req.headers['x-user-email'];
  const userRole = req.headers['x-user-role'];

  console.log(`🔐 [보안 감사 로그] 사용자 ${userEmail}(${userId})가 권한 등급 ${userRole}로 API를 호출했습니다.`);

  res.json({
    success: true,
    user: { id: userId, email: userEmail, role: userRole },
    data: "이 데이터는 제로 트러스트 API 게이트웨이 인증을 완벽히 필터링한 보안 원장 데이터입니다."
  });
});

app.listen(PORT, () => {
  console.log(`🚀 개발자 로컬 백엔드 서비스가 포트 ${PORT}에서 실행 중입니다.`);
});
```

---

## 🧹 4. 인프라 종료
테스트를 마친 뒤 백그라운드에서 실행 중인 샌드박스 컨테이너와 네트워크를 완전히 격리 해제하고 종료하려면 다음 명령을 사용합니다.

```bash
docker compose down
```
