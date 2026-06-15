"""ext-tools Service Manifest 조립 (extension-contract §254 정본).

manifest 의 tools[] 는 실제 등록된 어댑터만 반영한다 — Agent 가 manifest 수신 시
그 서비스 capability 를 전체 swap(E3) 하므로, 노출하지 않을 도구는 넣지 않는다.
"""
from typing import List, Dict, Any


def build_manifest(tools: List[Dict[str, Any]], sockets_grpc: str) -> Dict[str, Any]:
    return {
        "name": "ext-tools",
        "version": "1.0.0",
        "sockets": {"grpc": sockets_grpc},  # 절대경로=UDS / host:port=TCP (Agent make_ext_tool 자기서술 규약)
        "tools": tools,
        "events": [],                       # ext-tools 는 이벤트 미발행
        "context_contributions": [],        # pull형 도구만 — context 기여 없음(Agent 는 list 로 순회)
    }
