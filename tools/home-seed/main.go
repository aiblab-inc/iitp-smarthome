// home-seed — 통합/E2E 부트스트랩 툴. setup 마법사(D19 §4 ①~⑤)의 UI 없는 쌍둥이 +
// 테스트 fixture(전원 PIN·presence·매터 기기 시드). 순수 외부 REST 클라이언트(Tyk `:8080` 단일 진입,
// sim `:5600` 직접) — Redis/gRPC/WS 미사용. 멱등(재실행 안전). 정본: design/test-bootstrap-tool.md.
// 선례: tools/ext-seed. 작성 2026-06-22.
//
// 사용: SEED_FILE=<json> TYK_URL=http://tyk:8080 SIM_URL=http://matter-sim:5600 home-seed
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/shared-go/logger"
)

var log = logger.New("home-seed")

func fatal(msg string, args ...any) {
	log.Error(msg, args...)
	os.Exit(1)
}

// ─────────────────────────── 설정(env) ───────────────────────────

type config struct {
	seedFile      string
	tykURL        string // /idp/* + /api/* 단일 진입
	simURL        string // matter-sim /devices
	healthTimeout time.Duration
}

func loadConfig() config {
	c := config{
		seedFile:      os.Getenv("SEED_FILE"),
		tykURL:        envOr("TYK_URL", "http://tyk:8080"),
		simURL:        envOr("SIM_URL", "http://matter-sim:5600"),
		healthTimeout: 60 * time.Second,
	}
	if c.seedFile == "" {
		fatal("SEED_FILE not set")
	}
	if d := os.Getenv("HEALTH_TIMEOUT"); d != "" {
		if parsed, err := time.ParseDuration(d); err == nil {
			c.healthTimeout = parsed
		}
	}
	return c
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// ─────────────────────────── 시드 스키마 ───────────────────────────

type seed struct {
	Household map[string]any `json:"household"`
	Spaces    []seedSpace    `json:"spaces"`
	Floorplan *seedFloorplan `json:"floorplan"` // 선택 — 평면도 geometry(P4b)
	Admin     resident       `json:"admin"`     // 대표거주자 겸용 — PIN·프로필·presence 보유(P6/P7 전원 처리)
	Residents []resident     `json:"residents"`
}

type seedSpace struct {
	Name     string `json:"name"`
	SimSpace string `json:"sim_space"` // 선택 — 매터 시드 P8 전용(sim.space 매칭)
}

type account struct {
	Username string `json:"username"` // 로그인 아이디(v0.17.0 식별자, 불변)
	Email    string `json:"email"`    // 연락·복구용
	Password string `json:"password"`
	Name     string `json:"name"`
}

type resident struct {
	account
	Pin            string          `json:"pin"`
	ProfileData    map[string]any  `json:"profile_data"`
	PresenceDevice *presenceDevice `json:"presence_device"`
}

type presenceDevice struct {
	DeviceID   string   `json:"device_id"`
	HomeBssids []string `json:"home_bssids"`
}

// 평면도 geometry(선택, P4b) — rooms.space=공간 이름(→ space_id 해석). gateway PUT /api/floorplan.
type seedFloorplan struct {
	Width  float64                       `json:"width"`
	Height float64                       `json:"height"`
	Points map[string]map[string]float64 `json:"points"` // id → {x,y}
	Rooms  []seedRoom                    `json:"rooms"`
}
type seedRoom struct {
	ID      string   `json:"id"`
	Space   string   `json:"space"` // 공간 이름(런타임 space_id 해석)
	Corners []string `json:"corners"`
}

// ─────────────────────────── HTTP 클라이언트 ───────────────────────────

var httpc = &http.Client{Timeout: 15 * time.Second}

// raw 는 단일 HTTP 호출 — (status, body, err). 전송 실패만 err(폴링 루프가 재시도 판단).
func raw(method, url, bearer string, body any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return 0, nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data, nil
}

// call 은 전송 실패 시 fatal, 2xx면 out 디코드, status 반환.
func call(method, url, bearer string, body, out any) int {
	status, data, err := raw(method, url, bearer, body)
	if err != nil {
		fatal("http call failed", "method", method, "url", url, "err", err)
	}
	if out != nil && status >= 200 && status < 300 && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			log.Warn("response decode failed", "url", url, "err", err)
		}
	}
	if status >= 400 {
		log.Warn("non-2xx response", "method", method, "url", url, "status", status, "body", string(data))
	}
	return status
}

// ─────────────────────────── 응답 형태 ───────────────────────────

type setupStatus struct {
	Bootstrapped bool `json:"bootstrapped"`
}

type loginResp struct {
	AccessToken string `json:"access_token"`
}

type space struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type simDevice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Space       string `json:"space"`
	Type        string `json:"type"`
	PairingCode string `json:"pairing_code"`
}

type devicesResp struct {
	Assigned []struct {
		NodeID  string `json:"node_id"`
		Ep      int    `json:"ep"`
		Label   string `json:"label"`
		SpaceID string `json:"space_id"`
	} `json:"assigned"`
	Unassigned []struct {
		NodeID   string `json:"node_id"`
		Metadata struct {
			Endpoints []struct {
				Ep int `json:"ep"`
			} `json:"endpoints"`
		} `json:"metadata"`
	} `json:"unassigned"`
}

// ─────────────────────────── 단계 ───────────────────────────

func main() {
	cfg := loadConfig()

	raw0, err := os.ReadFile(cfg.seedFile)
	if err != nil {
		fatal("read seed file", "err", err)
	}
	var s seed
	if err := json.Unmarshal(raw0, &s); err != nil {
		fatal("parse seed file", "err", err)
	}

	idp := cfg.tykURL + "/idp"
	api := cfg.tykURL + "/api"

	// P0 — readiness 폴링(gateway 집계 + aib-auth). gateway엔 healthcheck 없어 본 폴링이 실 게이트.
	p0HealthWait(api, idp, cfg.healthTimeout)

	// P1 — bootstrap (D19 ①)
	var st setupStatus
	call(http.MethodGet, idp+"/setup/status", "", nil, &st)
	if st.Bootstrapped {
		log.Info("P1 bootstrap — already bootstrapped (skip)")
	} else {
		status := call(http.MethodPost, idp+"/setup/bootstrap", "",
			map[string]any{"admin": map[string]any{
				"username": s.Admin.Username, "email": s.Admin.Email, "password": s.Admin.Password, "name": s.Admin.Name,
			}}, nil)
		if status < 200 || status >= 300 {
			fatal("P1 bootstrap failed", "status", status)
		}
		log.Info("P1 bootstrap — created admin", "username", s.Admin.Username)
	}

	// P2 — admin login (D19 ②). JWT에 omnihub:resident 포함(G1) → ③④ 게이트 통과.
	adminToken := login(idp, s.Admin.Username, s.Admin.Password)
	if adminToken == "" {
		fatal("P2 admin login failed")
	}
	log.Info("P2 admin login OK")

	// P3 — household (D19 ③, PUT upsert=멱등)
	if len(s.Household) > 0 {
		status := call(http.MethodPut, api+"/household", adminToken, s.Household, nil)
		if status < 200 || status >= 300 {
			fatal("P3 household failed", "status", status)
		}
		log.Info("P3 household upserted")
	}

	// P4 — spaces (D19 ④). 이름 기준 diff 후 누락분만 생성. name→id 맵 구성.
	nameToID := p4Spaces(api, adminToken, s.Spaces)

	// P4b — floorplan geometry [선택]. rooms.space(이름)→space_id 해석 후 PUT /api/floorplan.
	// space_id→centroid 맵을 반환해 P8 이 커미셔닝 기기를 해당 방에 배치(placement)한다.
	var centroid map[string][2]float64
	if s.Floorplan != nil {
		centroid = p4bFloorplan(api, adminToken, s.Floorplan, nameToID)
	}

	// P5 — residents (D19 ⑤). username/email 존재(409)=skip.
	for _, r := range s.Residents {
		p5Resident(idp, adminToken, r)
	}

	// P6 — 프로필 미러 + PIN [fixture]. admin(대표거주자) 포함 **전원** 처리(admin 토큰=P2 재사용·재로그인 불요).
	// 전원 PIN 강제(월패드 PIN-chat 전제). 토큰 캐시(P7 재사용).
	allUsers := append([]resident{s.Admin}, s.Residents...)
	tokens := map[string]string{s.Admin.Username: adminToken}
	for _, r := range allUsers {
		t := tokens[r.Username]
		if t == "" {
			t = login(idp, r.Username, r.Password)
			if t == "" {
				log.Warn("P6 login failed", "username", r.Username)
				continue
			}
			tokens[r.Username] = t
		}
		// 프로필 미러 시드 — self PUT(B3 write-through → aib-auth + state:home:profiles + messenger_routing
		// 투영). /me=토큰 신원이라 id 불요·멱등(merge). 시드 직후 메신저(텔레그램) 라우팅 동작 보장
		// (flat account_telegram 키 = profileForm/projectMessengerRouting canon). setup.tsx 동형.
		if len(r.ProfileData) > 0 {
			status := call(http.MethodPut, api+"/member-profiles/me", t,
				map[string]any{"profile_data": r.ProfileData}, nil)
			if status < 200 || status >= 300 {
				log.Warn("P6 profile mirror seed failed", "username", r.Username, "status", status)
			} else {
				log.Info("P6 profile mirror seeded", "username", r.Username)
			}
		}
		if r.Pin != "" {
			status := call(http.MethodPut, idp+"/auth/me/pin", t,
				map[string]any{"current_password": r.Password, "new_pin": r.Pin}, nil)
			if status < 200 || status >= 300 {
				log.Warn("P6 setPin failed", "username", r.Username, "status", status)
			} else {
				log.Info("P6 PIN set", "username", r.Username)
			}
		}
	}

	// P7 — presence [fixture]. admin 포함 전원. one-shot이라 토큰 미영속 → 재실행 시 새 행(설계 §5 수용).
	for _, r := range allUsers {
		if r.PresenceDevice == nil {
			continue
		}
		t := tokens[r.Username]
		if t == "" {
			t = login(idp, r.Username, r.Password)
		}
		if t == "" {
			log.Warn("P7 presence — no token", "username", r.Username)
			continue
		}
		status := call(http.MethodPost, api+"/presence/device/register", t,
			map[string]any{"device_id": r.PresenceDevice.DeviceID, "home_bssids": r.PresenceDevice.HomeBssids}, nil)
		if status < 200 || status >= 300 {
			log.Warn("P7 presence register failed", "username", r.Username, "status", status)
		} else {
			log.Info("P7 presence registered", "username", r.Username, "device", r.PresenceDevice.DeviceID)
		}
	}

	// P8 — 매터 시드(커미셔닝 + 공간 할당 + 평면도 배치). admin=resident라 commission 가능(갭D).
	p8Matter(cfg.simURL, api, adminToken, s.Spaces, nameToID, centroid)

	log.Info("home-seed done")
}

// p0HealthWait 는 gateway /api/setup/status(keyless) + aib-auth /idp/setup/status 가 200을 줄 때까지 폴링.
func p0HealthWait(api, idp string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	targets := []string{api + "/setup/status", idp + "/setup/status"}
	for {
		ready := true
		for _, url := range targets {
			status, _, err := raw(http.MethodGet, url, "", nil)
			if err != nil || status < 200 || status >= 300 {
				ready = false
				break
			}
		}
		if ready {
			log.Info("P0 health-wait — stack ready")
			return
		}
		select {
		case <-ctx.Done():
			fatal("P0 health-wait timed out", "timeout", timeout.String())
		case <-time.After(2 * time.Second):
		}
	}
}

func login(idp, username, password string) string {
	var lr loginResp
	status := call(http.MethodPost, idp+"/auth/login", "",
		map[string]any{"username": username, "password": password}, &lr)
	if status < 200 || status >= 300 {
		return ""
	}
	return lr.AccessToken
}

func p4Spaces(api, token string, want []seedSpace) map[string]string {
	var existing []space
	call(http.MethodGet, api+"/spaces", token, nil, &existing)
	nameToID := map[string]string{}
	for _, sp := range existing {
		nameToID[sp.Name] = sp.ID
	}
	for _, w := range want {
		if _, ok := nameToID[w.Name]; ok {
			log.Info("P4 space exists (skip)", "name", w.Name)
			continue
		}
		var created space
		status := call(http.MethodPost, api+"/spaces", token, map[string]any{"name": w.Name}, &created)
		if status < 200 || status >= 300 || created.ID == "" {
			log.Warn("P4 space create failed", "name", w.Name, "status", status)
			continue
		}
		nameToID[w.Name] = created.ID
		log.Info("P4 space created", "name", w.Name, "id", created.ID)
	}
	return nameToID
}

func p5Resident(idp, token string, r resident) {
	// minimal 생성(setup.tsx 동형) — profile_data 는 P6 가 self PUT /api/member-profiles/me 로 단일 권위
	// write(B3 write-through → aib-auth + gateway 미러 + messenger_routing 투영). 여기서 직접 넣으면
	// aib-auth 에만 쓰여 gateway 미러가 비어(messenger 라우팅 단절) remirror 전까지 E2E 가 깨진다.
	body := map[string]any{
		"username": r.Username,
		"email":    r.Email,
		"password": r.Password,
		"name":     r.Name,
		"status":   "ACTIVE",
	}
	status := call(http.MethodPost, idp+"/admin/users", token, body, nil)
	switch {
	case status >= 200 && status < 300:
		log.Info("P5 resident created", "username", r.Username)
	case status == http.StatusConflict:
		log.Info("P5 resident exists (skip)", "username", r.Username)
	default:
		log.Warn("P5 resident create failed", "username", r.Username, "status", status)
	}
}

// p4bFloorplan — floorplan geometry PUT(rooms.space 이름→space_id 해석) + space_id→centroid 맵 반환(P8 배치용).
func p4bFloorplan(api, token string, fp *seedFloorplan, nameToID map[string]string) map[string][2]float64 {
	centroid := map[string][2]float64{}
	rooms := make([]map[string]any, 0, len(fp.Rooms))
	for _, r := range fp.Rooms {
		sid := nameToID[r.Space]
		if sid == "" {
			log.Warn("P4b floorplan room space unmatched (skip)", "space", r.Space)
			continue
		}
		rooms = append(rooms, map[string]any{"id": r.ID, "space_id": sid, "corners": r.Corners})
		var sx, sy, n float64
		for _, pid := range r.Corners {
			if p, ok := fp.Points[pid]; ok {
				sx += p["x"]
				sy += p["y"]
				n++
			}
		}
		if n > 0 {
			centroid[sid] = [2]float64{sx / n, sy / n}
		}
	}
	body := map[string]any{
		"width": fp.Width, "height": fp.Height, "points": fp.Points,
		"walls": []any{}, "doors": []any{}, "rooms": rooms,
	}
	status := call(http.MethodPut, api+"/floorplan", token, body, nil)
	if status < 200 || status >= 300 {
		log.Warn("P4b floorplan PUT failed", "status", status)
	} else {
		log.Info("P4b floorplan seeded", "rooms", len(rooms))
	}
	return centroid
}

// commissionWithRetry — Gateway 는 커미셔닝을 **한 번에 하나만** 허용하고 진행 중이면 409 를 낸다
// (svc-matter DM2 §1-1). 정상 경로에선 pollNewUnassigned 가 앞 기기의 완료를 보장하지만, 앞 기기가
// **실패**하면 matter 내부 타임아웃(60초)까지 잠금이 유지되는 반면 폴링은 30초에 포기하므로 다음
// 기기가 409 를 맞는다. 시드가 그 한 대 때문에 통째로 깨지지 않도록 잠금 해제를 기다렸다 재시도한다.
func commissionWithRetry(api, token, pairingCode, label string) int {
	const (
		retryInterval = 3 * time.Second
		maxWait       = 90 * time.Second // matter 60초 타임아웃 + 여유
	)
	deadline := time.Now().Add(maxWait)
	for {
		st := call(http.MethodPost, api+"/devices/commission", token,
			map[string]any{"pairing_code": pairingCode}, nil)
		if st != http.StatusConflict || time.Now().After(deadline) {
			return st
		}
		log.Info("P8 another commissioning in flight — waiting", "label", label)
		time.Sleep(retryInterval)
	}
}

// p8Matter — sim 기기를 기기별 직렬로 커미셔닝하고 시드 공간에 할당 + 평면도 centroid 에 배치(순수 REST 폴링 상관).
func p8Matter(simURL, api, token string, spaces []seedSpace, nameToID map[string]string, centroid map[string][2]float64) {
	var sims []simDevice
	status := call(http.MethodGet, simURL+"/devices", "", nil, &sims)
	if status < 200 || status >= 300 {
		log.Warn("P8 sim /devices unreachable — matter seed skipped", "status", status)
		return
	}

	assignedLabels := assignedLabelSet(api, token)
	placedPerSpace := map[string]int{} // 방별 배치 카운터(핀 겹침 방지용 소폭 오프셋)
	for _, sd := range sims {
		if assignedLabels[sd.Label] {
			log.Info("P8 device already assigned (skip)", "label", sd.Label)
			continue
		}
		spaceID := simSpaceToID(sd.Space, spaces, nameToID)

		before := unassignedNodeSet(api, token)
		st := commissionWithRetry(api, token, sd.PairingCode, sd.Label)
		if st != http.StatusAccepted {
			log.Warn("P8 commission not accepted", "label", sd.Label, "status", st)
			continue
		}

		node, eps := pollNewUnassigned(api, token, before, 30*time.Second)
		if node == "" {
			log.Warn("P8 commissioned node did not surface (timeout)", "label", sd.Label)
			continue
		}
		if spaceID == "" {
			log.Warn("P8 no sim_space mapping — leaving unassigned", "label", sd.Label, "sim_space", sd.Space, "node", node)
			continue
		}
		for _, ep := range eps {
			as := call(http.MethodPut, fmt.Sprintf("%s/devices/%s/%d", api, node, ep), token,
				map[string]any{"label": sd.Label, "space_id": spaceID}, nil)
			if as < 200 || as >= 300 {
				log.Warn("P8 assign failed", "label", sd.Label, "node", node, "ep", ep, "status", as)
				continue
			}
			log.Info("P8 device commissioned+assigned", "label", sd.Label, "node", node, "ep", ep, "space", spaceID)
		}

		// 평면도 배치(placement) — 방 centroid 에 핀 시드(노드당 1회·여러 기기는 3-wide 격자 오프셋으로
		// 겹침 방지). centroid 없으면(평면도 미시드) skip. 평면도 E2E 가시화(웹 토글·월패드 1차뷰).
		if c, ok := centroid[spaceID]; ok {
			k := placedPerSpace[spaceID]
			x := c[0] + float64(k%3-1)*0.7
			y := c[1] + float64(k/3)*0.7
			ps := call(http.MethodPut, fmt.Sprintf("%s/devices/%s/placement", api, node), token,
				map[string]any{"x": x, "y": y}, nil)
			if ps < 200 || ps >= 300 {
				log.Warn("P8 placement failed", "label", sd.Label, "node", node, "status", ps)
			} else {
				placedPerSpace[spaceID] = k + 1
				log.Info("P8 device placed", "label", sd.Label, "node", node, "x", x, "y", y)
			}
		}
	}
}

func simSpaceToID(simSpace string, spaces []seedSpace, nameToID map[string]string) string {
	for _, sp := range spaces {
		if sp.SimSpace == simSpace {
			return nameToID[sp.Name]
		}
	}
	return ""
}

func assignedLabelSet(api, token string) map[string]bool {
	var dr devicesResp
	call(http.MethodGet, api+"/devices", token, nil, &dr)
	set := map[string]bool{}
	for _, a := range dr.Assigned {
		if a.Label != "" {
			set[a.Label] = true
		}
	}
	return set
}

func unassignedNodeSet(api, token string) map[string]bool {
	var dr devicesResp
	call(http.MethodGet, api+"/devices", token, nil, &dr)
	set := map[string]bool{}
	for _, u := range dr.Unassigned {
		set[u.NodeID] = true
	}
	return set
}

// pollNewUnassigned 는 before 에 없던 미할당 노드가 등장할 때까지 폴링 → (node_id, eps).
func pollNewUnassigned(api, token string, before map[string]bool, timeout time.Duration) (string, []int) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		var dr devicesResp
		call(http.MethodGet, api+"/devices", token, nil, &dr)
		for _, u := range dr.Unassigned {
			if before[u.NodeID] {
				continue
			}
			eps := make([]int, 0, len(u.Metadata.Endpoints))
			for _, e := range u.Metadata.Endpoints {
				eps = append(eps, e.Ep)
			}
			if len(eps) == 0 {
				eps = []int{1} // 카탈로그 ep 미노출 시 기본 ep=1
			}
			return u.NodeID, eps
		}
		select {
		case <-ctx.Done():
			return "", nil
		case <-time.After(2 * time.Second):
		}
	}
}
