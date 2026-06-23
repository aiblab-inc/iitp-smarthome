# [요청] aib-auth — `/internal/users/{id}/profile` write 엔드포인트 신설 (B3)

> **From**: OmniHub (스마트홈 Agent) · **To**: aib-auth (아이브랩) · **작성** 2026-06-21
> **요지**: 기존 read 전용 S2S 프로필 API에 **write 1개**를 추가한다. 신규 인증 모델·scope·`/admin/*` 변경 **없음** — 기존 `UpdateMe`(self) 로직을 S2S로 미러하는 단일 핸들러.
> **대상 코드**: `services/auth-server-go` (정본 스펙 `0.0.0-dev` / v0.11.0 기준)

---

## 1. 배경 — 왜 필요한가

OmniHub Gateway는 거주자(세대원)의 동적 프로필(`profile_data`)을 **S2S로 읽어** 제어망 캐시에 미러링한다. 현재:

- **읽기**: `GET /internal/users/{id}/profile` (`GetS2sProfile`, `auth.go:1295`) — 존재.
- **쓰기(타 세대원)**: 보호자(admin)가 세대원 프로필을 편집하려면 `/admin/users/...`(USER admin 토큰)뿐인데, **Gateway는 service 토큰**이라 `/admin/*`에 진입할 수 없다(`VerifyAccessToken`이 `aud`=user·`typ`∈{Access,UserAccess}를 요구 → service 토큰 `aud`=internal·`typ`=ServiceAccess는 게이트 1단계에서 거부). **→ 읽기와 동일한 coarse S2S 모델의 write 엔드포인트가 1개 필요.**

이 엔드포인트는 **읽기 짝과 완전 동형**이며, 새로운 권한·토큰·라우트 그룹을 도입하지 않는다.

---

## 2. 엔드포인트 사양

| 항목 | 값 |
|---|---|
| **Method · Path** | `PUT /api/internal/users/{id}/profile` (`BASE_PATH=/api` 접두) |
| **라우트 배치** | `cmd/auth-server/main.go`의 `r.Route("/internal", …)` 블록 — 기존 `r.Get("/users/{id}/profile", authH.GetS2sProfile)`(`main.go:360`) 바로 옆 |
| **미들웨어** | 그룹 공통 `S2sAuthMiddleware` — **coarse**(유효 ServiceAccessToken = 접근 권한). 별도 scope/role 게이트 **없음**(read 짝과 동일) |
| **인증 주체** | 호출자는 OmniHub Gateway service client(`gateway-s2s`) 뿐. (호출자 인가 입도는 Gateway가 자기 `/api/member-profiles/*` 라우트에서 `admin:*`/self로 게이팅하므로 aib-auth는 coarse 유지.) |

라우트 추가(한 줄):

```go
// cmd/auth-server/main.go — /internal 그룹, GET 라인 옆
r.Put("/users/{id}/profile", authH.PutS2sProfile)
```

> **Method 비고**: 의미론이 **머지(부분 업데이트)** 라 `PATCH`도 무방하다. OmniHub Gateway는 합의된 메서드로 호출하므로 `PUT`/`PATCH` 중 택일해 알려주면 정렬한다(기본 제안 = `PUT`).

---

## 3. 동작 = 기존 `UpdateMe`(`auth.go:624`)의 S2S 버전

핵심: **이미 존재하는 self-프로필 갱신 로직(`UpdateMe`)을 그대로 재사용**하되, ① `authenticateUser`(USER 토큰) 대신 **path `{id}`**로 대상 지정, ② `name`은 다루지 않고 **`profile_data`만** 갱신한다.

### 3.1 요청 바디 (snake_case)

```json
{ "profile_data": { "<key>": <value>, "...": "..." } }
```

- `profile_data`는 `models.User.ProfileData`(`models.go:18`, JSON string, json tag `profile_data`)에 대응.

### 3.2 검증 — 기존 함수 재사용

```go
// helpers.go:82
validateProfileData(req.ProfileData, false)
```

- 두 번째 인자 `false` = **부분 업데이트**(required 체크 안 함, 제공된 필드만 regex/포맷 검증) — `UpdateMe`와 동일.
- 실패 시: `400` + `writeErrorKeyData(..., "ErrProfileFieldInvalidFormat", {"Key": failKey})` (M11 envelope).

### 3.3 머지 의미론 (`UpdateMe`와 동일 — full-replace 아님)

기존 `profileData`를 로드해 **제공된 키만 머지**하고, **값이 `null`인 키는 삭제**한다:

```go
var existing map[string]any
_ = json.Unmarshal([]byte(user.ProfileData), &existing)
if existing == nil { existing = map[string]any{} }
for k, v := range req.ProfileData {
    if v == nil { delete(existing, k) } else { existing[k] = v }
}
pBytes, _ := json.Marshal(existing)
updates := map[string]any{"profileData": string(pBytes)}
```

### 3.4 응답 = `GetS2sProfile`과 동일 형태 + 새 ETag

```json
{
  "id": "...", "email": "...", "name": "...", "status": "...",
  "roles": ["..."], "groups": ["..."],
  "profile_data": { ... },
  "updated_at": "<RFC3339>"
}
```

- ETag 헤더 갱신(read가 `If-None-Match`/304를 쓰므로 write 후 정합): `etag = sha256(user.ID + user.UpdatedAt.RFC3339)[:8]` (`GetS2sProfile`과 동일 산식).

### 3.5 오류

| 상황 | 응답 |
|---|---|
| 대상 user 부재 | `404` `ErrUserNotFoundDetail`(read 짝과 동일 키) |
| `profile_data` 누락/디코드 실패 | `400` `ErrInvalidRequest` |
| 필드 포맷 위반 | `400` `ErrProfileFieldInvalidFormat` `{Key}` |
| service 토큰 없음/무효 | `401` (S2sAuthMiddleware) |

---

## 4. 구현 스케치 (`PutS2sProfile`, `internal/handlers/auth.go`)

`UpdateMe`(`auth.go:624`) + `GetS2sProfile`(`auth.go:1295`)을 합친 형태:

```go
// PutS2sProfile — S2S로 대상 사용자의 profile_data를 머지 갱신 (UpdateMe의 S2S 버전)
func (h *AuthHandler) PutS2sProfile(w http.ResponseWriter, r *http.Request) {
    userID := chi.URLParam(r, "id")

    var req struct {
        ProfileData map[string]any `json:"profile_data"`
    }
    if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ProfileData == nil {
        writeErrorKey(w, r, http.StatusBadRequest, "ErrInvalidRequest")
        return
    }

    var user models.User
    if err := h.db.WithContext(r.Context()).Where("id = ?", userID).First(&user).Error; err != nil {
        writeErrorKey(w, r, http.StatusNotFound, "ErrUserNotFoundDetail")
        return
    }

    // 검증 (부분 업데이트 — required 체크 안 함)
    if failKey, err := validateProfileData(req.ProfileData, false); err != nil {
        writeErrorKeyData(w, r, http.StatusBadRequest, "ErrProfileFieldInvalidFormat", map[string]any{"Key": failKey})
        return
    }

    // 머지 (nil → 삭제) — UpdateMe와 동일
    var existing map[string]any
    _ = json.Unmarshal([]byte(user.ProfileData), &existing)
    if existing == nil { existing = map[string]any{} }
    for k, v := range req.ProfileData {
        if v == nil { delete(existing, k) } else { existing[k] = v }
    }
    pBytes, _ := json.Marshal(existing)

    if err := h.db.WithContext(r.Context()).Model(&models.User{}).
        Where("id = ?", userID).
        Updates(map[string]any{"profileData": string(pBytes)}).Error; err != nil {
        writeErrorKey(w, r, http.StatusInternalServerError, "ErrProfileUpdateFailed")
        return
    }

    // 감사 로깅 (service client = X-Service-ID, 대상 = userID)
    // audit.Record(r.Context(), r.Header.Get(constants.HeaderXServiceID), "profile.update", userID)

    var updated models.User
    _ = h.db.WithContext(r.Context()).Preload("Passkeys").Where("id = ?", userID).First(&updated)
    roleNames, _ := db.GetUserRoleNames(updated.ID)
    groupNames, _ := db.GetUserGroupNames(updated.ID)

    etagRaw := updated.ID + updated.UpdatedAt.Format(time.RFC3339)
    hash := sha256.Sum256([]byte(etagRaw))
    w.Header().Set(constants.HeaderETag, fmt.Sprintf(`"%x"`, hash[:8]))

    var parsed map[string]any
    _ = json.Unmarshal([]byte(updated.ProfileData), &parsed)
    response.WriteJSON(w, http.StatusOK, map[string]any{
        "id": updated.ID, "email": updated.Email, "name": updated.Name, "status": updated.Status,
        "roles": roleNames, "groups": groupNames,
        "profile_data": parsed, "updated_at": updated.UpdatedAt.Format(time.RFC3339),
    })
}
```

> 위 스케치는 방향 제시용이다. 기존 코드 컨벤션(에러 키·헬퍼·트랜잭션 경계)에 맞춰 조정해 무방하다.

---

## 5. 감사(audit)

`internal/audit`로 1건 기록 권장: 행위자=service client(`X-Service-ID` 헤더, `S2sAuthMiddleware`가 주입), 동작=`profile.update`, 대상=`userID`.

---

## 6. 건드리지 말 것 (범위 한정)

- `/admin/*` 라우트·핸들러 **무변경**.
- 신규 scope·role·per-client scope·audience·토큰 타입 **도입 없음**.
- 변경 표면 = **이 엔드포인트(라우트 1줄 + 핸들러 1개) + (선택) audit 1줄** 뿐.

---

## 7. 수용 기준 (테스트)

| # | 시나리오 | 기대 |
|---|---|---|
| 1 | 유효 service 토큰 + 유효 `profile_data` | `200`, profileData 머지 반영, `ETag` 변경(이전과 다름) |
| 2 | `profile_data`에 `null` 값 키 | 해당 키 **삭제** 확인 |
| 3 | 제공 안 한 기존 키 | **보존**(머지) 확인 |
| 4 | 잘못된 필드 포맷(예: `mobility:"foo"`) | `400` `ErrProfileFieldInvalidFormat` `{Key}` |
| 5 | 없는 `{id}` | `404` |
| 6 | service 토큰 없음/무효 | `401` (S2sAuthMiddleware) |
| 7 | write 직후 `GET /internal/users/{id}/profile` | 갱신 값 반영 + 동일 ETag |

---

## 부록 — 참조 코드 (services/auth-server-go)

| 항목 | 위치 |
|---|---|
| read 짝 `GetS2sProfile`(응답 형태·ETag 산식) | `internal/handlers/auth.go:1295` |
| self-write `UpdateMe`(머지·검증 패턴 원본) | `internal/handlers/auth.go:624` |
| 검증 함수 `validateProfileData(map, requireAll)` | `internal/handlers/helpers.go:82` |
| `User.ProfileData`(JSON string, `profile_data`) | `internal/models/models.go:18` |
| `/internal` 라우트 그룹·`S2sAuthMiddleware` | `cmd/auth-server/main.go` (`r.Route("/internal", …)`) |
