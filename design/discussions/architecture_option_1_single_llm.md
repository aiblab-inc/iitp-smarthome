# [옵션 1] 단일 강력 LLM 중심 LangGraph 스마트홈 에이전트 설계서

본 설계서는 로컬 미니 PC의 GPU 하드웨어 제약(VRAM 8GB~12GB) 하에서 가장 높은 시스템 안정성을 확보하고, 단 하나의 강력한 LLM 모델을 상시 VRAM에 로드하여 모든 상황별 LangGraph 노드 분기를 처리하는 **단일 LLM 중심 아키텍처**를 다룹니다.

---

## 1. 아키텍처 개요 및 물리 배치

단일 고성능 LLM(예: `Qwen-2.5-7B-Instruct-GPTQ-Int4` 또는 `Llama-3-8B-Instruct-Q4_K_M`)을 로컬 추론 엔진(vLLM 또는 Ollama)에 단 1개만 로드하여 실행합니다.

```
+─────────────────────────────────────────────────────────────────────────────+
|                         로컬 미니 PC (VRAM 8GB~12GB)                        |
|                                                                             |
|  +─────────────────────────+                     +───────────────────────+  |
|  |       GPU VRAM          |                     |    Active Client      |  |
|  |                         |                     |                       |  |
|  |  +───────────────────+  |                     |  +─────────────────+  |  |
|  |  |  Qwen-2.5-7B (4bit|  | ◄─── gRPC/HTTP ─────┼─►|   Agent Service |  |  |
|  |  |  [VRAM: ~5.5GB]   |  |                     |  |  (LangGraph)    |  |  |
|  |  +───────────────────+  |                     |  +─────────────────+  |  |
|  |                         |                     +───────────────────────+  |
|  +─────────────────────────+                                                |
+─────────────────────────────────────────────────────────────────────────────+
```

*   **VRAM 물리적 점유율**: 약 5.5GB 내외로 고정되어 대기하므로, 시스템 기본 VRAM 점유 및 CCTV 트랜스코딩 등 하드웨어 인코더(CUDA/NVENC) 가속 여유 공간이 넉넉히 확보됩니다.
*   **모델 스와핑(Swapping) 확률**: **0%** (단일 모델만 활성화되어 운영되므로 컨텍스트 스위칭 지연이 원천 소멸함).

---

## 2. LangGraph 상태(State) 및 노드 파이프라인

LangGraph 내부에서 단일 LLM 인스턴스를 공유하되, **각 노드에 바인딩되는 시스템 프롬프트(System Prompt)와 도구 정의(Tool Definition)를 동적으로 스위칭**하여 다중 모델처럼 행동하도록 구성합니다.

```mermaid
graph TD
    Start([사용자 요청 발화]) --> Node_Router["1. Intent Router Node<br>(System Prompt: 의도 분류기)"]
    Node_Router --> Branch{의도 판별}
    
    Branch -->|기기 제어 / 연쇄 추론| Node_Control["2. Control Node<br>(System Prompt: 제어기 + Tool Binding)"]
    Branch -->|일상 대화 / 정보 조회| Node_Chat["3. Chat Node<br>(System Prompt: 홈 어시스턴트 페르소나)"]
    
    Node_Control -->|Tool Call 발생| Node_ToolNode[Tool Execution Node]
    Node_ToolNode -->|Tool 결과 피드백| Node_Control
    
    Node_Control -->|제어 완료 / 실패| Node_Chat
    Node_Chat --> End([최종 자연어 스트리밍 응답])
```

### 2.1 State 스키마 정의
```python
from typing import Annotated, Sequence, TypedDict
from langchain_core.messages import BaseMessage
from langgraph.graph.message import add_messages

class SmartHomeState(TypedDict):
    # 대화 기록 상태 유지
    messages: Annotated[Sequence[BaseMessage], add_messages]
    # 인텐트 분류 결과
    intent: str  # "control" | "query" | "chitchat" | "clarify"
    # 현재 제어 대상 기기 메타 (Router 노드에서 채워짐)
    target_devices: list[dict]
    # 도구 호출 누적 카운트 (무한 루프 방지 R12 규격)
    tool_call_count: int
    # 최종 자연어 응답에 반영할 원본 텍스트 데이터
    execution_context: dict
```

### 2.2 노드별 상세 명세

#### ① Intent Router Node
*   **역할**: 사용자 발화를 분석하여 `SmartHomeState.intent` 값을 설정하는 분류 전용 노드.
*   **LLM 주입 프롬프트**:
    > 당신은 스마트홈의 의도 분류기입니다. 사용자의 입력을 분석하여 오직 다음 4가지 카테고리 중 하나로만 분류하십시오. 추가 설명 없이 JSON 포맷으로만 응답하십시오.
    > `{"intent": "control" | "query" | "chitchat" | "clarify"}`
*   **동작 매커니즘**:
    *   가벼운 JSON 출력 모드로 동작하며, 분류 결과를 State에 기록하고 LangGraph의 `conditional_edges`를 타고 다음 노드를 동적으로 결정합니다.

#### ② Control Node
*   **역할**: 실시간 기기 제어 명령을 파싱하고, `control_device` 단일 추상화 툴을 트리거하기 위한 노드.
*   **LLM 주입 프롬프트**:
    > 당신은 스마트홈 기기 제어 전용 에이전트입니다. 주어진 장치 현황과 공간 프로필을 완벽히 숙지하고, 사용자의 기기 동작 요청을 control_device 도구 호출로 변환하십시오.
*   **동작 매커니즘**:
    *   이 노드에서만 `control_device(node_id, ep, action, value)` 도구가 LLM 바인딩(bind_tools)으로 활성화됩니다.
    *   도구 호출 예외 발생 시 `ToolNode(handle_tool_error=True)`가 LLM에게 실패 상황을 피드백해 주어 복원 추론을 유도합니다.

#### ③ Chat Node
*   **역할**: 최종 제어 결과를 요약하거나 일반 일상 대화를 다정하고 명확하게 가공하는 페르소나 적용 노드.
*   **LLM 주입 프롬프트**:
    > 당신은 가족의 일상 생활을 보살피는 따뜻하고 유능한 스마트홈 비서 '오미(Omni)'입니다. 존댓말을 사용하여 사용자의 기기 제어 결과나 일상 질문에 대해 3문장 이내로 친근하게 답변해 주세요.
*   **동작 매커니즘**:
    *   도구가 없는 순수 대화형 모드로 기동하며, 앞선 제어 노드의 에러 정보 및 실행 컨텍스트를 친근한 문장으로 스트리밍 렌더링합니다.

---

## 3. 종합 평가 (장단점)

### 👍 장점
1.  **하드웨어 안정성 극대화**: VRAM이 약 5.5GB 이하로 사용이 완전 통제되어, 미니 PC에서 발생하는 센서 수집 스크립트, Redis IPC망, SQLite/DuckDB I/O 및 CCTV 백업 변환(`ffmpeg` 가속) 등이 GPU 자원 고갈 없이 매우 안정적으로 공존합니다.
2.  **톤앤매너 및 페르소나 일관성**: 단 하나의 모델이 모든 노드의 텍스트 생성을 주도하므로, 사용자가 느끼는 챗 비서의 성격, 어조, 세세한 말투가 항상 일치하여 고품질의 UX를 선사합니다.
3.  **관리 및 테스트 용이성**: 모델이 1개이므로 개발 환경 구성과 Ollama/vLLM 버전 업그레이드가 매우 심플하며, 단일 프롬프트 튜닝(Prompt Engineering)을 통해 도메인 변경에 유연하게 대응 가능합니다.

### 👎 단점
1.  **단순 명령어 응답 지연**: "거실 불 꺼줘"와 같이 즉각적인 실행이 필요한 1초 미만의 단순 제어조차도 무거운 7B/8B 모델의 의도 판별(Router) 단계를 거치게 되어, SLM 단독 기동 아키텍처 대비 전체 반응 속도가 소폭 느릴 수 있습니다 (평균 1.2s ~ 1.8s 소요).
2.  **연산 낭비**: 인텐트 판별이나 단순 상식 질문 등 초소형 모델로도 100% 처리 가능한 작업에 매번 7B 전체 레이어 연산량을 사용하므로, GPU 소모 전력 및 연산 자원이 낭비되는 비효율이 있습니다.
