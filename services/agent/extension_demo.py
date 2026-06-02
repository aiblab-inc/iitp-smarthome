#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
OmniHub 스마트홈 LLM 에이전트 확장 서비스 연동 실증 예제 데모 (D7 설계 기준)
설명: 날씨, 미세먼지, 엘리베이터 호출, 차량 입차 알림 서비스의 Manifest를 
     Redis Shared Cache에 적재하고, 에이전트 단에서 동적 컨텍스트 기여 프레임워크(Dynamic Context Contribution)
     및 SafeFormatter 가드레일을 통해 실시간 시스템 프롬프트(HomeContext)로 조립하는 전체 메커니즘을 실증합니다.
"""

import os
import json
import string
import asyncio
import redis.asyncio as aioredis
from typing import Dict, Any

# --------------------------------------------------------------------------
# 1. SafeFormatter 구현 (KeyError 가드레일 설계 반영)
# --------------------------------------------------------------------------
class SafeFormatter(string.Formatter):
    """
    JSON 상태 속성이 일시적으로 누락되더라도 에이전트가 크래시되지 않고, 
    안전하게 `{N/A: key 누락}` 템플릿으로 우회하는 커스텀 포맷터.
    """
    def get_value(self, key, args, kwargs):
        if isinstance(key, str):
            return kwargs.get(key, f"{{N/A: {key} 누락}}")
        return super().get_value(key, args, kwargs)

# --------------------------------------------------------------------------
# 2. Mock 확장 서비스 Manifest 및 실시간 상태 명세 정의
# --------------------------------------------------------------------------
EXTENSIONS_MANIFESTS = {
    # (1) 야외 기상 상황 (Weather Service)
    "weather": {
        "name": "weather",
        "version": "1.0.0",
        "tools": [],
        "events": ["omnihub:event:weather:current_updated"],
        "context_contributions": {
            "section_title": "현재 야외 기상 상황 (Outdoor Weather)",
            "redis_cache_key": "omnihub:weather:state",
            "format_template": "날씨상태: {condition}, 야외기온: {temp}°C (체감: {feelsLikeC}°C), 야외습도: {humidityPct}%, 1시간 강수량: {precipitationMm}mm"
        },
        "logging": { "enabled": True, "retention_days": 30 }
    },
    # (2) 실내 종합 공기질 모니터링 (Indoor-Air Service)
    "indoor-air": {
        "name": "indoor-air",
        "version": "1.0.0",
        "tools": [
            {
                "name": "activate_air_purifier",
                "description": "실내 공기청정기를 특정 운전 모드로 가동합니다.",
                "input_schema": { "mode": "string" }
            }
        ],
        "events": ["omnihub:event:indoor_air:quality_changed"],
        "context_contributions": {
            "section_title": "실내 종합 공기질 상태 (Indoor Air Quality)",
            "redis_cache_key": "omnihub:air_quality:state",
            "format_template": "미세먼지(PM2.5): {pm25}ug/m3 (등급: {pm25_grade}), CO2 농도: {co2}ppm, 환기 권장 여부: {ventilation_required}"
        },
        "logging": { "enabled": False }
    },
    # (3) 아파트 엘리베이터 호출 서비스 (Elevator Service)
    "elevator": {
        "name": "elevator",
        "version": "1.0.0",
        "tools": [
            {
                "name": "call_elevator",
                "description": "엘리베이터를 사용자 거주 층으로 미리 호출합니다.",
                "input_schema": { "direction": "string", "target_floor": "integer" }
            }
        ],
        "events": ["omnihub:event:elevator:status_changed"],
        "context_contributions": {
            "section_title": "아파트 엘리베이터 상태 (Elevator Status)",
            "redis_cache_key": "omnihub:elevator:state",
            "format_template": "엘리베이터 위치: {current_floor}층, 현재 상태: {status}"
        },
        "logging": { "enabled": True, "retention_days": 7 }
    },
    # (4) 아파트 차량 입차 등록 알림 서비스 (Parking Service)
    "parking": {
        "name": "parking",
        "version": "1.0.0",
        "tools": [],
        "events": ["omnihub:event:parking:car_entered"],
        "context_contributions": {
            "section_title": "아파트 차량 주차 상태 (Parking Status)",
            "redis_cache_key": "omnihub:parking:state",
            "format_template": "최근 입차 차량: {last_entered_car} (입차시각: {entry_time}), 등록 입주민 차량 여부: {registered}"
        },
        "logging": { "enabled": True, "retention_days": 15 }
    }
}

# 각 확장 서비스의 실시간 Redis 상태 캐시 데이터
EXTENSIONS_STATES = {
    "omnihub:weather:state": {
        "condition": "구름 조금",
        "temp": "23.8",
        "feelsLikeC": "24.2",
        "humidityPct": "55",
        "precipitationMm": "0.0"
    },
    "omnihub:air_quality:state": {
        "pm25": "14",
        "pm25_grade": "좋음",
        "co2": "512",
        "ventilation_required": "아니오"
    },
    "omnihub:elevator:state": {
        "current_floor": "12",
        "status": "하행 중 (정지 예정)"
    },
    "omnihub:parking:state": {
        "last_entered_car": "12가 3456 (그랜저)",
        "entry_time": "18:42",
        "registered": "예 (입주민 전용)"
    }
}

# --------------------------------------------------------------------------
# 3. Dynamic Context Simulator 클래스 정의
# --------------------------------------------------------------------------
class DynamicContextSimulator:
    def __init__(self, redis_client):
        self.redis = redis_client
        self.extensions: Dict[str, Any] = {}
        self.formatter = SafeFormatter()

    async def load_extensions_from_redis(self):
        """(자가치유) Redis Shared Cache에서 활성화된 확장 서비스 manifest를 리로드"""
        print("\n[Simulator] Redis에서 확장 서비스 Manifest를 동적으로 읽어들이는 중...")
        services_raw = await self.redis.hgetall("omnihub:services")
        
        self.extensions.clear()
        for svc_name_bytes, manifest_bytes in services_raw.items():
            svc_name = svc_name_bytes.decode("utf-8")
            manifest_str = manifest_bytes.decode("utf-8")
            try:
                self.extensions[svc_name] = json.loads(manifest_str)
                print(f"  ▶ [Manifest 탑재 성공] 서비스: '{svc_name}' (v{self.extensions[svc_name].get('version')})")
            except Exception as e:
                print(f"  ▶ [오류] 서비스 '{svc_name}' manifest 파싱 실패: {e}")

    async def build_prompt_context(self) -> str:
        """
        D7 규격에 따른 인메모리 초고속 동적 컨텍스트 조립기
        가드레일 탑재: 1) KeyError 방어 (SafeFormatter), 2) Prompt Overflow 1,000자 제한
        """
        lines = []
        lines.append("==================================================")
        lines.append("             스마트홈 실시간 정보 (Dynamic Context) ")
        lines.append("==================================================")

        for svc_name, manifest in self.extensions.items():
            contrib = manifest.get("context_contributions")
            if not contrib:
                continue
            
            section_title = contrib.get("section_title", f"[{svc_name} 정보]")
            redis_key = contrib.get("redis_cache_key")
            format_template = contrib.get("format_template")
            
            if not redis_key or not format_template:
                continue

            # 1. 100% 인메모리 고속 렌더링을 위해 Redis에서 실시간 값 획득 (UDS TCP direct)
            state_raw = await self.redis.hgetall(redis_key)
            state_dict = {k.decode("utf-8"): v.decode("utf-8") for k, v in state_raw.items()}

            # 2. SafeFormatter 적용하여 누락 값 {N/A} 대체
            try:
                formatted_text = self.formatter.format(format_template, **state_dict)
            except Exception as fe:
                formatted_text = f"[포맷 에러] 상태 변환 실패: {fe}"

            # 3. Prompt Overflow 방어 (최대 1,000자 제한)
            if len(formatted_text) > 1000:
                formatted_text = formatted_text[:997] + "..."

            lines.append(f"\n■ {section_title}")
            lines.append(f"  {formatted_text}")

        return "\n".join(lines)

# --------------------------------------------------------------------------
# 4. E2E 실증 시나리오 실행
# --------------------------------------------------------------------------
async def main():
    print("======================================================================")
    print("  OmniHub 확장 서비스 동적 컨텍스트 기여(Dynamic Context Contribution) 실증 데모")
    print("======================================================================\n")

    # 1. Redis 연결
    # 운영 환경의 UDS 소켓 우선 시도, 실패 시 127.0.0.1 TCP 6379 포트로 폴백
    redis_uds_path = "/var/run/omnihub/redis.sock"
    if os.path.exists(redis_uds_path):
        print(f"[연결] Redis Unix Domain Socket 접속 시도 ({redis_uds_path})...")
        redis = aioredis.Redis(unix_socket_path=redis_uds_path)
    else:
        print("[연결] UDS 소켓 미발견. 로컬 TCP 6379 포트로 접속 시도...")
        redis = aioredis.Redis(host="127.0.0.1", port=6379)

    try:
        await redis.ping()
        print("[연결] Redis Shared Cache 연결에 성공하였습니다.\n")
    except Exception as e:
        print(f"[오류] Redis 연결에 실패했습니다. (Redis 데몬 구동 여부를 확인해 주세요): {e}")
        return

    # 2. Redis에 확장 서비스 시드 데이터 시드 주입
    print("[시드 주입] 4가지 확장 서비스 Manifest 및 실시간 상태 정보를 Redis에 등록 중...")
    
    # 2.1 Manifest 등록 (omnihub:services 해시)
    for svc_name, manifest in EXTENSIONS_MANIFESTS.items():
        await redis.hset("omnihub:services", svc_name, json.dumps(manifest))
    
    # 2.2 실시간 상태 등록
    for redis_key, state_data in EXTENSIONS_STATES.items():
        await redis.hset(redis_key, mapping=state_data)

    print("[시드 주입] 주입이 완료되었습니다.\n")

    # 3. 시뮬레이터 구동 및 동적 컨텍스트 생성
    simulator = DynamicContextSimulator(redis)
    
    # 3.1 Redis로부터 Manifest 로드
    await simulator.load_extensions_from_redis()
    
    # 3.2 시스템 프롬프트용 실시간 컨텍스트 렌더링
    prompt_context = await simulator.build_prompt_context()
    print("\n[출력] 조립 완료된 LLM 시스템 프롬프트(HomeContext) 기여 명세:")
    print(prompt_context)

    # --------------------------------------------------------------------------
    # 4. KeyError 가드레일 (SafeFormatter) 기능 실증 검증
    # --------------------------------------------------------------------------
    print("\n" + "="*70)
    print(" [가드레일 실증 1] 미세먼지(pm25) 속성이 소멸하여 KeyError 상황이 터질 때")
    print("="*70)
    
    # 미세먼지 키 고의 삭제
    await redis.hdel("omnihub:air_quality:state", "pm25")
    print("▶ [조치] 'omnihub:air_quality:state' 에서 'pm25' 속성을 고의로 영구 삭제하였습니다.")
    
    # 프롬프트 재생성
    new_prompt = await simulator.build_prompt_context()
    print("\n[출력] KeyError 가드레일 방어 후 렌더링 결과:")
    print(new_prompt)

    # --------------------------------------------------------------------------
    # 5. 확장 서비스 gRPC CallTool 정의 및 바인딩 설명
    # --------------------------------------------------------------------------
    print("\n" + "="*70)
    print(" [확장 툴 호출 원리 실증 2] gRPC ExtToolsService.CallTool 연동 규격")
    print("="*70)
    print("에이전트가 LangGraph 추론 과정 중 도구 호출을 수행하는 시나리오:")
    
    # elevator 및 indoor-air 서비스 도구 정보 파싱
    for svc_name, manifest in simulator.extensions.items():
        tools = manifest.get("tools", [])
        if tools:
            print(f"\n▶ 서비스 '{svc_name}'가 노출한 LangGraph Tools:")
            for tool in tools:
                print(f"   * 도구명: {tool['name']}")
                print(f"   * 설명: {tool['description']}")
                print(f"   * 입력 스키마: {json.dumps(tool['input_schema'])}")
                
                # UDS 바인딩 설명
                uds_socket = f"/var/run/omnihub/{svc_name}-grpc.sock"
                print(f"   * gRPC 호출 포워딩 타깃 소켓: {uds_socket}")
                print(f"   * 호출 프로토콜: CallTool(service='{svc_name}', tool='{tool['name']}', payload=...)")

    print("\n E2E 실증 데모 시나리오가 성공적으로 완수되었습니다.")
    print("======================================================================")

    # 리소스 정리
    await redis.close()

if __name__ == "__main__":
    asyncio.run(main())
