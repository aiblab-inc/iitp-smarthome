package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	pbAgent "github.com/aiblab/govproject/iitp-smarthome/nextomnihome/packages/proto/agent"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// handleChatSessions proxies GET /api/chat/sessions → Agent ListChatSessions (D29).
// 본인 격리(§29.1): user_id 는 클라가 지정하지 않는다 — 세션 user.id 를 서버측 강제 주입한다.
func (s *GatewayServer) handleChatSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, ok := s.authorize(w, r, "omnihub:resident")
	if !ok {
		return
	}
	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	resp, err := s.agentClient.ListChatSessions(rpcCtx, &pbAgent.ListChatSessionsRequest{
		UserId: sess.ID, // 토큰 신원 주입 — 클라 전달값 무시
		Limit:  50,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, http.StatusOK, resp.Sessions)
}

// handleChatHistory proxies GET /api/chat/history?session_id=… → Agent GetChatHistory (D29).
// 본인 격리(§29.1): user_id 서버측 주입 → 타인 session_id 는 빈 결과(LIKE/thread_id 게이트).
func (s *GatewayServer) handleChatHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, ok := s.authorize(w, r, "omnihub:resident")
	if !ok {
		return
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		http.Error(w, "400 Bad Request: session_id required", http.StatusBadRequest)
		return
	}
	rpcCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	resp, err := s.agentClient.GetChatHistory(rpcCtx, &pbAgent.GetChatHistoryRequest{
		UserId:    sess.ID, // 토큰 신원 주입 — 클라 전달값 무시
		SessionId: sessionID,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, http.StatusOK, resp.Messages)
}

// handleAutomationRules proxies CRUD for automation rules to Agent gRPC.
// Routes: GET/POST /api/automation/rules · PUT(전체 편집)/PATCH(토글)/DELETE /api/automation/rules/{id}
func (s *GatewayServer) handleAutomationRules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Extract optional rule_id from path (/api/automation/rules/{id})
	parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	var ruleID string
	if len(parts) >= 5 && parts[4] != "" {
		ruleID = parts[4]
	}

	switch r.Method {
	case http.MethodGet:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, err := s.agentClient.ListAutomationRules(rpcCtx, &pbAgent.ListAutomationRulesRequest{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, resp.Rules)

	case http.MethodPost:
		// 폼(웹) 생성 — 액션 3종(control/notify/direct_control). actor=세션 user_id(created_by, 작성자 표시).
		// 필드 검증(트리거·direct_control commands·severity/audience)은 Agent 정본 경로에 위임(INVALID_ARGUMENT→400).
		sess, ok := s.authorize(w, r, "omnihub:resident")
		if !ok {
			return
		}
		var body struct {
			Name          string `json:"name"`
			TriggerEvents string `json:"trigger_events"`
			ActionType    string `json:"action_type"`
			Action        string `json:"action"`
			Severity      string `json:"severity"`
			Audience      string `json:"audience"`
			DedupField    string `json:"dedup_field"`
			DedupWindow   int32  `json:"dedup_window"`
			Template      string `json:"template"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			http.Error(w, "Bad Request: name is required", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.CreateAutomationRule(rpcCtx, &pbAgent.CreateAutomationRuleRequest{
			Name: body.Name, TriggerEvents: body.TriggerEvents, ActionType: body.ActionType,
			Action: body.Action, Severity: body.Severity, Audience: body.Audience,
			DedupField: body.DedupField, DedupWindow: body.DedupWindow, Template: body.Template,
			CreatedBy: sess.ID,
		})
		if err != nil {
			http.Error(w, err.Error(), automationErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusCreated, rule)

	case http.MethodPut:
		// 폼(웹) 전체 편집 — 부분수정(전달 필드만). action_type·source·seed_key 불변(클래스 변경=삭제+재생성).
		// actor=세션 user_id(updated_by, 마지막 변경자). 필드 검증은 Agent 정본 경로에 위임.
		sess, ok := s.authorize(w, r, "omnihub:resident")
		if !ok {
			return
		}
		if ruleID == "" {
			http.Error(w, "Bad Request: rule_id required", http.StatusBadRequest)
			return
		}
		// 포인터 = 미전달(생략) 구분 → proto optional 로 1:1 매핑(전달된 필드만 수정).
		var body struct {
			Name          *string `json:"name"`
			TriggerEvents *string `json:"trigger_events"`
			Action        *string `json:"action"`
			Severity      *string `json:"severity"`
			Audience      *string `json:"audience"`
			DedupField    *string `json:"dedup_field"`
			DedupWindow   *int32  `json:"dedup_window"`
			Template      *string `json:"template"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		req := &pbAgent.UpdateAutomationRuleRequest{RuleId: ruleID, UpdatedBy: sess.ID}
		req.Name = body.Name
		req.TriggerEvents = body.TriggerEvents
		req.Action = body.Action
		req.Severity = body.Severity
		req.Audience = body.Audience
		req.DedupField = body.DedupField
		req.DedupWindow = body.DedupWindow
		req.Template = body.Template
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.UpdateAutomationRule(rpcCtx, req)
		if err != nil {
			http.Error(w, err.Error(), automationErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, rule)

	case http.MethodPatch:
		// enabled 토글 전용(전체 편집은 PUT). actor=세션 user_id(updated_by="마지막 변경").
		sess, ok := s.authorize(w, r, "omnihub:resident")
		if !ok {
			return
		}
		if ruleID == "" {
			http.Error(w, "Bad Request: rule_id required", http.StatusBadRequest)
			return
		}
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rule, err := s.agentClient.ToggleAutomationRule(rpcCtx, &pbAgent.ToggleAutomationRuleRequest{
			RuleId: ruleID, Enabled: body.Enabled, UpdatedBy: sess.ID,
		})
		if err != nil {
			http.Error(w, err.Error(), automationErrToHTTP(err))
			return
		}
		jsonResponse(w, http.StatusOK, rule)

	case http.MethodDelete:
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		if ruleID == "" {
			http.Error(w, "Bad Request: rule_id required", http.StatusBadRequest)
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := s.agentClient.DeleteAutomationRule(rpcCtx, &pbAgent.DeleteAutomationRuleRequest{RuleId: ruleID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]string{"status": "deleted"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// handleAutomationSuggestions proxies automation suggestion endpoints to Agent gRPC.
// Routes: GET /api/automation/suggestions
//
//	POST /api/automation/suggestions/{id}/approve
//	POST /api/automation/suggestions/{id}/reject
func (s *GatewayServer) handleAutomationSuggestions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/"), "/")
	var suggestionID, action string
	if len(parts) >= 5 && parts[4] != "" {
		suggestionID = parts[4]
	}
	if len(parts) >= 6 && parts[5] != "" {
		action = parts[5]
	}

	switch {
	case r.Method == http.MethodGet && suggestionID == "":
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, err := s.agentClient.GetPendingSuggestions(rpcCtx, &pbAgent.GetPendingSuggestionsRequest{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, resp.Suggestions)

	case r.Method == http.MethodPost && suggestionID != "" && action == "approve":
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		resp, err := s.agentClient.ApproveSuggestion(rpcCtx, &pbAgent.ApproveSuggestionRequest{SuggestionId: suggestionID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]any{"ok": resp.Ok, "rule_id": resp.RuleId})

	case r.Method == http.MethodPost && suggestionID != "" && action == "reject":
		if _, ok := s.authorize(w, r, "omnihub:resident"); !ok {
			return
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := s.agentClient.RejectSuggestion(rpcCtx, &pbAgent.RejectSuggestionRequest{SuggestionId: suggestionID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]string{"status": "rejected"})

	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

// automationErrToHTTP maps an Agent automation gRPC failure to a refined HTTP status.
// 검증 실패(트리거·commands·severity)=400, 룰 부재=404, 그 외(연결·내부)=502.
func automationErrToHTTP(err error) int {
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.InvalidArgument:
			return http.StatusBadRequest
		case codes.NotFound:
			return http.StatusNotFound
		}
	}
	return http.StatusBadGateway
}
