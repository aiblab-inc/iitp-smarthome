# -*- coding: utf-8 -*-
"""
OmniHub 스마트홈 LLM 에이전트 Fast-Path Bypass Parser 모듈 (D18 설계 기준)
설명: 단순 1단계 기기 제어 발화를 50ms 미만으로 초고속 매칭 및 추출하여,
     무거운 7B LLM (Slow-Path)으로 넘어가지 않고 direct RPC를 홉 처리하게 돕습니다.
"""

import os
import re
import json
from typing import Dict, Any, List, Optional, Tuple
from omnihub_shared.logger import get_logger
from control_cl import ACTION_CL  # action→cl 단일 정본(core 와 공유, D25 §25.5-c) — 경량 모듈

log = get_logger("agent")  # 규약: service="agent" 단일 (CLAUDE.md 로깅 규격)

# 예약·조건·규칙 의도 가드: 이런 표현이 있으면 "지금 제어"가 아니라 "미래 자동 실행 규칙"
# 이므로 fast-path bypass 를 하지 않고 LLM(create_*_rule)으로 폴백한다(라이브 E2E
# 2026-06-23: "매일 아침 7시에 거실등 켜줘" 가 즉시 제어로 새던 버그). 즉시 제어("거실등
# 켜줘"·"지금 꺼줘")는 매칭하지 않도록 스케줄/조건/규칙에 특화된 토큰만 둔다.
_SCHEDULE_GUARD_RE = re.compile(
    r"매일|매주|매월|매년|평일|주말|마다|매번"                 # 반복 주기
    r"|예약|자동화|규칙|루틴|스케줄|타이머"                     # 규칙 등록 의도
    r"|\d+\s*시|\d+\s*분|\d+\s*시간|정각"                       # 미래 시각(7시·30분 후·3시간)
    r"|하면|되면|으면|열리면|닫히면|감지|없으면|있으면|들어오면|나가면|올 때|갈 때"  # 조건 트리거
)


class FastPathParser:
    def __init__(self, home_context=None, config_path: str = None):
        self.home = home_context
        # 설정 파일 경로 디폴트 지정
        if config_path is None:
            config_path = os.path.join(os.path.dirname(__file__), "fast_path_config.json")
        self.config_path = config_path

        # 1. 정적 키워드 기본 사전 로드
        self.static_config = self._load_static_config()

        # 2. Redis 병합된 최종 사전 및 컴파일 캐시용 필드
        self.merged_config = json.loads(json.dumps(self.static_config))
        self.compiled_regex: Optional[re.Pattern] = None

    def _load_static_config(self) -> Dict[str, Any]:
        """로컬 JSON 설정에서 기본 정적 사전 로드 (Fail-Safe)"""
        try:
            if os.path.exists(self.config_path):
                with open(self.config_path, "r", encoding="utf-8") as f:
                    return json.load(f)
        except Exception as e:
            log.error("Failed to load local fast_path_config.json. Falling back to hardcoded dictionaries.", err=str(e))
        
        # fallback default hardcoded config
        return {
            "device_type_keywords": {
                "lighting": ["불", "등", "조명", "전등"],
                "doorlock": ["문", "도어락", "현관문"],
                "valve": ["물", "밸브", "급수"],
                "blind": ["블라인드", "커튼"]
            },
            "action_verb_maps": {
                "lighting": {"on": ["켜줘", "켜"], "off": ["꺼줘", "꺼"]},
                "doorlock": {"lockDoor": ["잠가줘", "닫아"], "unlockDoor": ["열어줘", "열어"]},
                "valve": {"open": ["열어줘", "열어"], "close": ["잠가줘", "닫아"]},
                "blind": {"upOrOpen": ["올려줘", "올려"], "downOrClose": ["내려줘", "내려"]}
            }
        }

    async def merge_redis_override(self, redis_client):
        """
        Redis Shared Cache에서 맞춤형 추가 키워드를 읽어와 인메모리 합성(Merge) 수행
        Key: omnihub:state:request:fast_path (redis-keys.md §128 정본 — Gateway 생산, FastPathParser 소비)
        Format: HGETALL -> {"소등": "lighting:off", "개방": "valve:open"}
        """
        try:
            overrides = await redis_client.hgetall("omnihub:state:request:fast_path")
            if not overrides:
                return

            # 머지 전 원본 딥카피 복제
            new_config = json.loads(json.dumps(self.static_config))

            for word_bytes, map_bytes in overrides.items():
                word = word_bytes.decode("utf-8")
                mapping_str = map_bytes.decode("utf-8")
                
                # mapping_str format: "category:action" or "category:device"
                parts = mapping_str.split(":")
                if len(parts) < 2:
                    continue
                
                cat, target = parts[0], parts[1]
                
                if target == "device":
                    # 기기 지칭 유류어 추가
                    if cat in new_config["device_type_keywords"]:
                        if word not in new_config["device_type_keywords"][cat]:
                            new_config["device_type_keywords"][cat].append(word)
                else:
                    # 제어 액션 동사 추가
                    action = target
                    if cat in new_config["action_verb_maps"]:
                        if action in new_config["action_verb_maps"][cat]:
                            if word not in new_config["action_verb_maps"][cat][action]:
                                new_config["action_verb_maps"][cat][action].append(word)

            self.merged_config = new_config
            log.info("Successfully merged Redis overrides into fast-path static configs")
        except Exception as e:
            log.error("Failed to merge fast-path overrides from Redis", err=str(e))

    def hot_compile(self):
        """
        [Hot-Compile 캐싱]
        HomeContext의 공간 목록 및 기기 목록과 정적 사전을 합성하여 O(1) 수준의 단일 Regex 빌드
        """
        if not self.home:
            log.warning("HomeContext is missing. Fast-Path Bypass is running in dry-run mode.")
            return

        # 1. 동적 공간 패턴군 빌드 (예: 거실|안방|작은방)
        spaces_names = [sp["name"] for sp in self.home.spaces if sp.get("name")]
        if not spaces_names:
            # spaces가 없으면 공간은 매칭에서 옵션으로 뺌
            spaces_pattern = ""
        else:
            # 특수문자 이스케이프 및 합치기
            escaped_spaces = [re.escape(name) for name in spaces_names]
            spaces_pattern = f"(?P<space>{'|'.join(escaped_spaces)})?"

        # 2. 동적 기기 라벨명 및 정적 카테고리 매칭군 빌드
        # HomeContext에 있는 기기들의 실존 label 패턴 포함
        device_labels = []
        for dev in self.home.devices.values():
            label = dev.get("label")
            if label:
                device_labels.append(re.escape(label))

        # 모든 정적 기기 키워드 합치기
        all_static_devs = []
        for keywords in self.merged_config["device_type_keywords"].values():
            all_static_devs.extend([re.escape(k) for k in keywords])

        combined_dev_keywords = list(set(device_labels + all_static_devs))
        # [버그 수정 1] 정규식 OR 빌드 시, 긴 단어가 먼저 매치되도록 문자열 길이 기준 내림차순 정렬 수행
        combined_dev_keywords.sort(key=len, reverse=True)
        device_pattern = f"(?P<device>{'|'.join(combined_dev_keywords)})"

        # 3. 모든 동사 합치기
        all_verbs = []
        for cat_verbs in self.merged_config["action_verb_maps"].values():
            for verb_list in cat_verbs.values():
                all_verbs.extend([re.escape(v) for v in verb_list])
        
        verbs_pattern = f"(?P<action>{'|'.join(list(set(all_verbs)))})"

        # 수치 옵션 패턴 (예: "30도", "50% 로")
        value_pattern = r"((?P<value>\d+)\s*(도|%|퍼센트|레벨)?)?"

        # 전체 결합 정규식: [공간] + [수치] + [기기] + [동사] 구조 유연 조립
        # 한국어 구어체 유연화 (공간과 기기 사이 임의의 조사나 공백 허용)
        # 예: "거실 에 불 을 켜줘", "안방 도어락 을 잠가"
        full_pattern = f"({spaces_pattern})?\\s*.*?{device_pattern}\\s*(을|를|의)?\\s*.*?{value_pattern}\\s*{verbs_pattern}"
        
        try:
            self.compiled_regex = re.compile(full_pattern, re.IGNORECASE)
            log.info("Fast-Path Bypass Regex compiled successfully")
        except Exception as e:
            log.error("Critically failed to compile Fast-Path Bypass Regex pattern", err=str(e), event="chat.fast_path_compile_failed")

    def parse(self, utterance: str) -> Optional[Dict[str, Any]]:
        """
        사용자 발화를 정밀하게 파킹하여 Bypass 제어 홉 페이로드 생성
        성공 시: {"node_id": "xxx", "ep": 1, "action": "on", "value": None} 반환
        가드레일: 다중 매칭 모호성 감지 시 즉각 None (Fallback) 반환
        """
        if not self.compiled_regex:
            return None

        # [예약·조건·규칙 가드] 시점·주기·조건·규칙 의도 표현이 있으면 즉시 제어가 아니라
        # 자동화 규칙 등록이므로 bypass 하지 않고 LLM(create_*_rule)으로 폴백(None 반환).
        if _SCHEDULE_GUARD_RE.search(utterance):
            return None

        # [혁신적 가드레일 레이어] 발화에 기기 라벨이 통째로 포함되어 있는지 선제 확인 (정규식의 공간/명사 분열 모호성 원천 예방)
        if self.home:
            exact_matches = []
            for (node_id, ep), dev in self.home.devices.items():
                if ep == 0:
                    continue
                label = dev.get("label", "")
                if label and label in utterance:
                    exact_matches.append((node_id, ep, dev))

            if len(exact_matches) == 1:
                node_id, ep, dev = exact_matches[0]
                matched_action = None
                matched_cl = None
                value = None

                # 발화에서 수치 추출 시도
                val_match = re.search(r"(\d+)", utterance)
                if val_match:
                    value = int(val_match.group(1))

                # 발화에 포함된 동작 동사 스캔 — cl 은 action 에서 해소(§25.5-c), 게이트도 그 cl 기준
                for action_maps in self.merged_config["action_verb_maps"].values():
                    for act_name, verbs in action_maps.items():
                        cl = ACTION_CL.get(act_name)
                        if cl is None or cl not in dev.get("clusters", {}):
                            continue
                        if any(verb in utterance for verb in verbs):
                            matched_action = act_name
                            matched_cl = cl
                            break
                    if matched_action:
                        break

                if matched_action:
                    log.info("Fast-Path Bypass CONFIRMED via Exact Label Containment", target_label=dev['label'], node_id=node_id, ep=ep, action=matched_action, value=value, event="chat.fast_path_hit")
                    return {
                        "node_id": node_id,
                        "ep": ep,
                        "cl": matched_cl,
                        "action": matched_action,
                        "value": value,
                        "target_label": dev["label"]
                    }


        # 1. 정규식 1홉 매칭 시도
        match = self.compiled_regex.search(utterance)
        if not match:
            return None

        groups = match.groupdict()
        space_name = groups.get("space")
        device_name = groups.get("device")
        action_verb = groups.get("action")
        value_str = groups.get("value")

        if not device_name or not action_verb:
            return None

        log.debug("Fast-Path match candidate identified", space=space_name, device=device_name, action=action_verb, value=value_str)

        # [버그 수정 2] 동사가 여러 카테고리에 속할 수 있으므로, 매칭 가능한 모든 (category, action) 후보군 수집
        possible_actions = []
        for cat, action_maps in self.merged_config["action_verb_maps"].items():
            for act_name, verbs in action_maps.items():
                if action_verb in verbs:
                    possible_actions.append((cat, act_name))

        if not possible_actions:
            return None

        # 3. 실존 기기 매핑 및 [다중 매칭 모호성 가드레일] 작동
        matched_candidates = []
        
        # 3.1 HomeContext 공간 맵 빌드
        space_id = None
        if space_name and self.home:
            for sp in self.home.spaces:
                if sp["name"] == space_name:
                    space_id = sp["id"]
                    break

        if not self.home:
            return None

        # 3.2 실존 디바이스들과 시맨틱 비교
        for (node_id, ep), dev in self.home.devices.items():
            # ep 0 (Root Node)은 제어 대상에서 제외 (R08)
            if ep == 0:
                continue

            # (A) 공간 조건이 명시되었을 때 공간 일치 여부 검증
            if space_id and dev.get("space_id") != space_id:
                continue

            # (B) 기기 라벨명이 정확히 일치하거나, 지칭어 키워드가 포함되었는지 대조
            label = dev.get("label", "")
            
            # [버그 수정 2의 연장] 후보 액션들 중, 현재 기기가 그 action 의 cl(§25.5-c, action→cl)을
            # 실제로 보유하는지 검증. (cat→단일 cl 가정 폐기 — 디밍 조명 등 멀티-cluster 누수 차단)
            valid_action_for_dev = None  # (cat, act_name, cl)
            for cat, act_name in possible_actions:
                cl = ACTION_CL.get(act_name)
                if cl is None or cl not in dev.get("clusters", {}):
                    continue
                # 기기 라벨명이 정확히 일치하는 경우
                if device_name == label:
                    valid_action_for_dev = (cat, act_name, cl)
                    break
                # 지칭어 키워드 대조
                static_keywords = self.merged_config["device_type_keywords"].get(cat, [])
                if any(kw in label or kw in device_name for kw in static_keywords):
                    valid_action_for_dev = (cat, act_name, cl)
                    break

            if valid_action_for_dev:
                matched_candidates.append((node_id, ep, dev, valid_action_for_dev))

        # 3.4 [가드레일 1: 다중 매칭 모호성 차단]
        # 타겟팅 대상 기기가 2개 이상 조밀 매칭되면 direct 홉을 포기하고 LLM Fallback
        if len(matched_candidates) > 1:
            log.warning("Fast-Path rejected due to multi-device ambiguity", candidates_count=len(matched_candidates), event="chat.fast_path_reject")
            return None

        # 3.5 [가드레일 2: 매칭 대상 기기 없음]
        if not matched_candidates:
            log.info("Fast-Path rejected: No physical device capability matches.", event="chat.fast_path_reject")
            return None

        # 4. 단일 제어 타겟 획득 성공 (Bypass 확정)
        node_id, ep, dev, (matched_category, matched_action, matched_cl) = matched_candidates[0]
        value = int(value_str) if value_str else None

        log.info("Fast-Path Bypass CONFIRMED", target_label=dev['label'], node_id=node_id, ep=ep, action=matched_action, value=value, event="chat.fast_path_hit")

        return {
            "node_id": node_id,
            "ep": ep,
            "cl": matched_cl,
            "action": matched_action,
            "value": value,
            "target_label": dev["label"]
        }
