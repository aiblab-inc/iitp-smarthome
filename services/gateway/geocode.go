package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// kakaoAddressURL is the Kakao Local 주소검색 endpoint. 패키지 var 로 둬 테스트에서
// httptest 서버로 오버라이드한다(네트워크 비의존 단위검증).
var kakaoAddressURL = "https://dapi.kakao.com/v2/local/search/address.json"

const geocodeTimeout = 5 * time.Second

// geocodeAddress resolves a Korean address to WGS84 (lat, lon) via Kakao Local
// 주소검색 API (GAP A 선택지 A — household lat/lon 서버 파생).
//
// best-effort: 키 부재·네트워크/HTTP 오류·미매칭이면 ok=false 를 반환하고 호출부가
// graceful degrade 한다(lat/lon 미설정 — 주소·날씨격자는 영향 없음).
//
// ⚠️ Kakao 관례: documents[0].x=경도(lon), .y=위도(lat). 매핑 시 뒤집지 말 것
// (반환 = lat=y, lon=x).
func geocodeAddress(ctx context.Context, apiKey, address string) (lat, lon string, ok bool) {
	if apiKey == "" || address == "" {
		return "", "", false
	}
	cctx, cancel := context.WithTimeout(ctx, geocodeTimeout)
	defer cancel()

	q := url.Values{"query": {address}, "size": {"1"}}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, kakaoAddressURL+"?"+q.Encode(), nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("Authorization", "KakaoAK "+apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", false
	}

	var body struct {
		Documents []struct {
			X string `json:"x"` // 경도(lon)
			Y string `json:"y"` // 위도(lat)
		} `json:"documents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || len(body.Documents) == 0 {
		return "", "", false
	}
	d := body.Documents[0]
	// 좌표 유효성 가드 — 비정상 응답(빈/비실수 문자열) 방어.
	if _, err := strconv.ParseFloat(d.X, 64); err != nil {
		return "", "", false
	}
	if _, err := strconv.ParseFloat(d.Y, 64); err != nil {
		return "", "", false
	}
	return d.Y, d.X, true // lat=y, lon=x
}
