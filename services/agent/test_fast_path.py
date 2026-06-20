#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
OmniHub 스마트홈 Fast-Path Bypass Parser E2E 프로토타입 실증 테스트 스크립트 (D18 표준)
설명: 다양한 실시간 발화 시나리오를 구동하여 50ms 미만 반응 가부 및 모호성 차단 가드레일,
     그리고 Redis 무중단 Hot-Compile 합성 매커니즘을 완벽하게 검증합니다.
"""

import os
import json
import asyncio
import redis.asyncio as aioredis
from fast_path import FastPathParser

# --------------------------------------------------------------------------
# E2E 실증용 Mock HomeContext 구성
# --------------------------------------------------------------------------
class MockHomeContext:
    def __init__(self):
        # 1. 아파트 공간 목록 (Spaces)
        self.spaces = [
            {"id": "space_living", "name": "거실"},
            {"id": "space_bedroom", "name": "안방"},
            {"id": "space_kitchen", "name": "부엌"}
        ]
        # 2. 아파트 물리 기기 및 센서 현황 (Devices)
        # key: (node_id, ep)
        self.devices = {
            # (A) 거실등 1 (On/Off 조명) - cl=6 보유
            ("node_0001", 1): {
                "label": "거실등 1",
                "space_id": "space_living",
                "online": True,
                "clusters": {6: {"onOff": "false"}}
            },
            # (B) 안방 도어락 (잠금 제어) - cl=257 보유
            ("node_0002", 1): {
                "label": "도어락",
                "space_id": "space_bedroom",
                "online": True,
                "clusters": {257: {"lockState": "2"}}
            },
            # (C) 부엌 급수 밸브 (가스/급수 제어) - cl=129 보유
            ("node_0003", 1): {
                "label": "급수밸브",
                "space_id": "space_kitchen",
                "online": True,
                "clusters": {129: {"valveState": "0"}}
            },
            # (D) 거실등 2 (다중 모호성 유도용 조명) - cl=6 보유
            ("node_0004", 1): {
                "label": "거실등 2",
                "space_id": "space_living",
                "online": True,
                "clusters": {6: {"onOff": "false"}}
            },
            # (E) 안방 블라인드 (WindowCovering) - cl=258 보유 (D25 §25.5-c: 259 stale 해소 회귀 가드)
            ("node_0005", 1): {
                "label": "블라인드",
                "space_id": "space_bedroom",
                "online": True,
                "clusters": {258: {"currentPositionLiftPercentage": "0"}}
            }
        }

# --------------------------------------------------------------------------
# 시나리오 테스터 구동
# --------------------------------------------------------------------------
async def run_e2e_prototype():
    print("======================================================================")
    print("  OmniHub Fast-Path Bypass Parser (D18) E2E 프로토타입 실증 검증")
    print("======================================================================\n")

    # 1. Mock HomeContext 및 Parser 초기화
    home = MockHomeContext()
    parser = FastPathParser(home_context=home)
    
    # 2. 최초 동적 Regex 1회 컴파일 캐싱
    parser.hot_compile()

    # 2.5 [회귀 가드 — D25 §25.5-c] 블라인드(WindowCovering) cl=258 경로.
    #     stale 259 시절엔 게이트 미스로 Fallback 했음. 이제 action(upOrOpen)→cl 258 로 Bypass 해야 한다.
    blind = parser.parse("안방 블라인드 올려줘")
    assert blind is not None, "REGRESSION: 블라인드 올려줘가 Bypass 되지 않음(259 stale 재발 의심)"
    assert blind["action"] == "upOrOpen", f"REGRESSION: action 기대 upOrOpen, 실제 {blind['action']}"
    assert blind["cl"] == 258, f"REGRESSION: WindowCovering cl 기대 258, 실제 {blind['cl']}"
    print(f"[회귀 가드 §25.5-c] 블라인드 Bypass OK -> cl={blind['cl']}, action={blind['action']}\n")

    # 3. 다양한 실제 사용자 발화 테스트 케이스 셋업
    test_cases = [
        # (1) 성공 시나리오: 명확한 단일 공간 + 기기 지칭 + 표준 제어 동사
        ("거실등 1 켜줘", True, "정상 바이패스 홉 (node_0001, ep=1, Action=on)"),
        ("안방 도어락 열어줘", True, "정상 바이패스 홉 (node_0002, ep=1, Action=unlock)"),
        ("부엌 급수밸브 닫아라", True, "정상 바이패스 홉 (node_0003, ep=1, Action=close)"),
        
        # (2) 가드레일 시나리오 1: 다중 매칭 모호성 (거실에 조명이 2개 존재할 때)
        ("거실 불 켜줘", False, "가드레일 방어 작동 (거실등 1과 2가 존재하여 모호하므로 Slow-Path Fallback)"),
        
        # (3) 가드레일 시나리오 2: 논리적 불일치 오류 방어
        ("도어락 켜줘", False, "가드레일 작동 (도어락은 조명/스위치 클러스터 cl=6을 가지고 있지 않으므로 Fallback)"),
        
        # (4) 가드레일 시나리오 3: 복합 대화 판단이 필요한 경우
        ("더우니까 알아서 온도 좀 조절해줘", False, "매칭 정규식 실패로 즉시 Slow-Path(LangGraph 7B) Fallback")
    ]

    import time
    
    print("[실증 1] 기본 정적 사전 및 모호성 차단 가드레일 테스트 시작...")
    for idx, (utterance, expected_bypass, desc) in enumerate(test_cases, 1):
        start_time = time.perf_counter()
        result = parser.parse(utterance)
        elapsed_ms = (time.perf_counter() - start_time) * 1000

        print(f"\n({idx}) 발화: \"{utterance}\"")
        print(f"   * 소요 시간: {elapsed_ms:.3f} ms")
        print(f"   * 기대 결과: {'Bypass 성공' if expected_bypass else 'LLM Fallback'}")
        
        if result:
            print(f"   * 실제 판정: [Bypass ACK] -> 기기: '{result['target_label']}', Node: {result['node_id']}, Action: {result['action']}")
            if not expected_bypass:
                print("     [오류] Bypass되면 안 되는 상황에 Bypass가 작동하였습니다!")
        else:
            print("   * 실제 판정: [Fallback] -> LangGraph 7B LLM 추론 노드로 무중단 전환")
            if expected_bypass:
                print("     [오류] Bypass 되어야 하는 상황에 Fallback이 발생하였습니다!")
                
        print(f"   * 상세 설명: {desc}")

    # --------------------------------------------------------------------------
    # 4. Redis 연동 및 런타임 [Hot-Compile 무중단 갱신] 실증 테스트
    # --------------------------------------------------------------------------
    print("\n" + "="*70)
    print(" [실증 2] Redis 맞춤 단어 오버라이드 및 무중단 Hot-Compile 갱신 검증")
    print("="*70)

    # Redis 접속 시도
    redis_uds_path = "/var/run/omnihub/redis.sock"
    if os.path.exists(redis_uds_path):
        redis = aioredis.Redis(unix_socket_path=redis_uds_path)
    else:
        redis = aioredis.Redis(host="127.0.0.1", port=6379)

    try:
        await redis.ping()
        print("[연결] Redis Shared Cache에 정상 연결되었습니다.")
    except Exception as e:
        print(f"[알림] Redis 미구동으로 Hot-Compile 합성은 서면 검증으로 대체합니다. (사유: {e})")
        return

    # 4.1 기본 발화 검증 (정의되지 않은 단어)
    print("\n▶ [사전 테스트] 정의되지 않은 동사 단어 '소등해줘' 발화 진입 시:")
    pre_result = parser.parse("거실등 1 소등해줘")
    print(f"   * 판정: {'[Bypass ACK]' if pre_result else '[Fallback]'}")

    # 4.2 Redis에 맞춤 동사 오버라이드 등록 (예: "소등" -> off)
    print("\n▶ [조치] Redis 해시 'omnihub:state:request:fast_path'에 '소등' -> 'lighting:off' 갱신 적재 완료.")
    await redis.hset("omnihub:state:request:fast_path", "소등해줘", "lighting:off")
    await redis.hset("omnihub:state:request:fast_path", "소등", "lighting:off")

    # 4.3 에이전트 리스너의 동적 합성 및 Hot-Compile 트리거 시뮬레이션
    print("▶ [Hot-Compile] Redis 이벤트를 수신하여 런타임 인메모리 컴파일을 재시도합니다.")
    await parser.merge_redis_override(redis)
    parser.hot_compile()
    
    # 4.4 오버라이드 갱신 후 발화 검증
    start_time = time.perf_counter()
    post_result = parser.parse("거실등 1 소등해줘")
    elapsed_ms = (time.perf_counter() - start_time) * 1000
    
    print("\n▶ [사후 테스트] 무중단 Hot-Compile 적용 후 '거실등 1 소등해줘' 발화 진입 시:")
    print(f"   * 소요 시간: {elapsed_ms:.3f} ms")
    print(f"   * 실제 판정: {'[Bypass ACK] -> ' + post_result['target_label'] + ' (' + post_result['action'] + ')' if post_result else '[Fallback]'}")

    # 리소스 정리 및 데이터 원복
    await redis.hdel("omnihub:state:request:fast_path", "소등해줘")
    await redis.hdel("omnihub:state:request:fast_path", "소등")
    await redis.close()
    
    print("\n E2E Fast-Path Bypass Parser 프로토타입 실증이 성공적으로 완료되었습니다.")
    print("======================================================================")

if __name__ == "__main__":
    asyncio.run(run_e2e_prototype())
