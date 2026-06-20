package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"
)

// Manager — 서비스 레이어(store+runtime+signer 소유). gRPC 어댑터(server.go)와 reconcile 루프(step④)가
// 공유하는 단일 비즈니스 로직 지점. 컨테이너 제어는 reconcileOne 한 곳으로 모은다(중복 방지).
type Manager struct {
	store  *Store
	rt     Runtime
	signer *Signer
	log    *slog.Logger
}

func NewManager(store *Store, rt Runtime, signer *Signer, log *slog.Logger) *Manager {
	return &Manager{store: store, rt: rt, signer: signer, log: log}
}

// ── 에러 분류(server.go 가 gRPC code 로 매핑) ────────────────────────────────
// ErrNotFound 는 store.go 정의 재사용(NOT_FOUND).

// ErrAlreadyExists — AddCatalogEntry name 충돌(ALREADY_EXISTS).
var ErrAlreadyExists = errors.New("extension already exists")

// ErrFailedPrecondition — 현재 상태에서 불가한 전이(FAILED_PRECONDITION).
var ErrFailedPrecondition = errors.New("operation not allowed in current state")

// StructError — 구조 위반(INVALID_ARGUMENT, 거부·미저장): 자유 키·예약 env 덮어쓰기·malformed 엔트리.
type StructError struct{ Msg string }

func (e *StructError) Error() string { return e.Msg }
func structErr(format string, a ...any) error {
	return &StructError{Msg: fmt.Sprintf(format, a...)}
}

// 예약 env(Supervisor 주입 전용 — 사용자 덮어쓰기 금지, extension-lifecycle §7.3).
const (
	envExtToken   = "OMNIHUB_EXT_TOKEN"
	envRelayGRPC  = "OMNIHUB_RELAY_GRPC"
	envListenPort = "OMNIHUB_LISTEN_PORT"
)

func isReservedEnv(k string) bool {
	switch k {
	case envExtToken, envRelayGRPC, envListenPort:
		return true
	}
	return false
}

// 예약 코어 서비스명(확장 name 충돌 금지 — service-name DNS·sys:services 키 충돌 방지, §7.3).
var reservedCoreNames = map[string]bool{
	"gateway": true, "agent": true, "matter": true, "scheduler": true,
	"ext-tools": true, "relay": true, "supervisor": true, "omnihub-redis": true,
}

// ── AddCatalogEntry ─────────────────────────────────────────────────────────

// AddCatalogEntry 는 외부 카탈로그 엔트리(Struct)를 검증·파싱해 state='cataloged' 로 적재한다.
func (m *Manager) AddCatalogEntry(entry *structpb.Struct) error {
	if entry == nil {
		return structErr("entry is required")
	}
	ext, err := catalogFromStruct(entry)
	if err != nil {
		return err // StructError(INVALID_ARGUMENT)
	}
	if err := m.store.InsertCatalog(*ext); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: %s", ErrAlreadyExists, ext.Name)
		}
		return err
	}
	m.log.Info("catalog entry added", "name", ext.Name, "version", ext.Version)
	return nil
}

// catalogFromStruct 는 엔트리 Struct 를 Extension(카탈로그 컬럼)으로 파싱·검증한다(§8.5).
func catalogFromStruct(entry *structpb.Struct) (*Extension, error) {
	m := entry.AsMap()

	name, _ := m["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, structErr("entry.name is required")
	}
	if !validExtName(name) {
		return nil, structErr("invalid name %q (allowed [a-z0-9-], 2-40 chars)", name)
	}
	if reservedCoreNames[name] {
		return nil, structErr("name %q collides with reserved core service", name)
	}

	version, _ := m["version"].(string)
	if version == "" {
		return nil, structErr("entry.version is required")
	}
	imageURL, _ := m["image_url"].(string)
	if imageURL == "" {
		return nil, structErr("entry.image_url is required")
	}

	envSchema, err := subObjectJSON(m, "env_schema", true)
	if err != nil {
		return nil, err
	}
	manifest, err := subObjectJSON(m, "manifest", true)
	if err != nil {
		return nil, err
	}
	volumeSpec, err := subObjectJSON(m, "volume_spec", false)
	if err != nil {
		return nil, err
	}
	resourceLimits, err := subObjectJSON(m, "resource_limits", false)
	if err != nil {
		return nil, err
	}
	desc, _ := m["description"].(string)

	return &Extension{
		Name:           name,
		Version:        version,
		ImageURL:       imageURL,
		Description:    desc,
		EnvSchema:      envSchema,
		VolumeSpec:     volumeSpec,
		ResourceLimits: resourceLimits,
		Manifest:       manifest,
	}, nil
}

// subObjectJSON 은 엔트리의 하위 객체 필드를 JSON 문자열로 직렬화한다(required 면 부재 시 StructError).
func subObjectJSON(m map[string]any, key string, required bool) (string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		if required {
			return "", structErr("entry.%s is required", key)
		}
		return "", nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return "", structErr("entry.%s must be an object", key)
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", structErr("entry.%s malformed: %v", key, err)
	}
	return string(b), nil
}

// ── Provision ───────────────────────────────────────────────────────────────

// ProvisionResult — Provision 결과(server 가 ProvisionResponse 로 매핑).
type ProvisionResult struct {
	State         string // "validated" | "validation_failed"
	ConfigVersion int64
	Msg           string
}

// Provision 은 env 전체 셋을 검증·머지·저장한다(running 이면 FAILED_PRECONDITION). 구조 위반=StructError(거부),
// 내용 위반=validation_failed(저장). 머지 규칙: non-empty=설정/회전, empty/부재=기존 유지(clear 없음).
func (m *Manager) Provision(name string, submitted map[string]string) (*ProvisionResult, error) {
	ext, err := m.store.Get(name)
	if err != nil {
		return nil, err // ErrNotFound
	}
	// running 중 재-Provision 금지(상태머신에 running→provision 엣지 없음, §8.4).
	if ext.State == "running" || ext.State == "enabled" {
		return nil, fmt.Errorf("%w: cannot provision while %s (disable first)", ErrFailedPrecondition, ext.State)
	}

	merged, structE, validationMsg := validateAndMergeEnv(ext.EnvSchema, ext.EnvJSON, submitted)
	if structE != nil {
		return nil, structE // INVALID_ARGUMENT(거부·미저장)
	}

	state := "validated"
	if validationMsg != "" {
		state = "validation_failed"
	}
	cv, err := m.store.SaveProvision(name, merged, state, validationMsg)
	if err != nil {
		return nil, err
	}
	m.log.Info("provisioned", "name", name, "state", state, "config_version", cv)
	return &ProvisionResult{State: state, ConfigVersion: cv, Msg: validationMsg}, nil
}

// envSchemaField — env_schema 항목(필수 부분만; 표시명·설명은 검증 비관여).
type envSchemaField struct {
	Required bool     `json:"required"`
	Type     string   `json:"type"` // "string"|"int"|"bool"|"" (기본 string)
	Enum     []string `json:"enum"`
}

// validateAndMergeEnv 는 제출 env 를 검증·머지한다.
//   - 구조 위반(반환 error=StructError): 예약 env 덮어쓰기 · env_schema 밖 자유 키.
//   - 내용 위반(반환 validationMsg≠""): required 미충족 · enum/type 위반.
//
// 머지: 기존에서 시작 → submitted 의 non-empty 값만 덮어씀(empty/부재=유지). 반환 mergedJSON 은 저장용.
func validateAndMergeEnv(schemaJSON, existingJSON string, submitted map[string]string) (mergedJSON string, structE error, validationMsg string) {
	schema := map[string]envSchemaField{}
	if schemaJSON != "" {
		if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
			return "", structErr("env_schema malformed: %v", err), ""
		}
	}
	existing := map[string]string{}
	if existingJSON != "" {
		_ = json.Unmarshal([]byte(existingJSON), &existing)
	}

	// 구조 검증: 제출 키는 예약 env 가 아니고 schema 선언 키여야 한다.
	for k := range submitted {
		if isReservedEnv(k) {
			return "", structErr("env key %q is reserved (Supervisor-injected, cannot override)", k), ""
		}
		if _, ok := schema[k]; !ok {
			return "", structErr("env key %q not declared in env_schema", k), ""
		}
	}

	// 머지(non-empty=설정/회전, empty/부재=유지).
	merged := map[string]string{}
	maps.Copy(merged, existing)
	for k, v := range submitted {
		if v != "" {
			merged[k] = v
		}
	}

	// 내용 검증(머지 결과 대상).
	var msgs []string
	for key, field := range schema {
		val, present := merged[key]
		if field.Required && (!present || val == "") {
			msgs = append(msgs, fmt.Sprintf("%s: required", key))
			continue
		}
		if !present || val == "" {
			continue
		}
		if len(field.Enum) > 0 && !slices.Contains(field.Enum, val) {
			msgs = append(msgs, fmt.Sprintf("%s: must be one of %v", key, field.Enum))
		}
		if field.Type == "int" && !isInt(val) {
			msgs = append(msgs, fmt.Sprintf("%s: must be int", key))
		}
		if field.Type == "bool" && val != "true" && val != "false" {
			msgs = append(msgs, fmt.Sprintf("%s: must be bool", key))
		}
	}

	b, _ := json.Marshal(merged)
	return string(b), nil, strings.Join(msgs, "; ")
}

// ── GetConfig ─────────────────────────────────────────────────────────────

// GetConfig 는 저장된 확장 1개를 반환한다(server 가 GetConfigResponse 로 매핑).
func (m *Manager) GetConfig(name string) (*Extension, error) {
	return m.store.Get(name)
}

// ── helpers ─────────────────────────────────────────────────────────────────

var extNameRe = regexp.MustCompile(`^[a-z0-9-]{2,40}$`)

func validExtName(s string) bool { return extNameRe.MatchString(s) }

// isUniqueViolation 은 sqlite UNIQUE 제약 위반(name 충돌)을 식별한다(modernc.org/sqlite 에러 문자열).
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func isInt(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}
