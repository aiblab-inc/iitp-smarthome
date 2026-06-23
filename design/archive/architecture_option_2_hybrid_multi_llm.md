# [옵션 2] SLM + LLM 하이브리드 로컬 VRAM 최적화 설계서

본 설계서는 스마트홈 미니 PC의 물리적 GPU 메모리(VRAM 8GB~12GB) 한계 내에서, 초경량 SLM(1.5B)과 메인 LLM(7B)을 동시 메모리 로딩(Active) 상태로 유지하여 극도의 반응 속도와 고품질 제어 능력을 조화시킨 **하이브리드 다중 LLM 아키텍처**를 다릅니다.

---

## 1. VRAM 공존 배치 및 메모리 제약 제어

두 모델을 백엔드 엔진(Ollama/vLLM)에 동시에 올려놓기 위해 **양자화 사양을 정교하게 조합**하여 물리 VRAM 충돌(OOM) 및 모델 스와핑(Swapping)을 원천 차단합니다.

```
+─────────────────────────────────────────────────────────────────────────────+
|                         로컬 미니 PC (VRAM 8GB~12GB)                        |
|                                                                             |
|  +──────────────────────────────────────────────────+  +─────────────────+  |
|  |                    GPU VRAM                      |  |  Agent Service  |  |
|  |                                                  |  |  (LangGraph)    |  |
|  |  +──────────────────────+ +───────────────────+  |  |                 |  |
|  |  | Qwen-2.5-1.5B-Q8_0   | | Qwen-2.5-7B-Int4  |  |  |  +───────────+  |  |
|  |  | [VRAM: ~1.8GB]       | | [VRAM: ~4.8GB]    |  |  |  | SLM Client|  |  |
|  |  +──────────────────────+ +───────────────────+  | ◄┼──┼───────────+  |  |
|  |                                                  |  |  | LLM Client|  |  |
|  |  [기본 시스템 및 CUDA Overhead: ~1.5GB]           |  |  +───────────+  |  |
|  |  [여유 VRAM 버퍼: ~2.9GB]                         |  |                 |  |
|  +──────────────────────────────────────────────────+  +─────────────────+  |
+─────────────────────────────────────────────────────────────────────────────+
```

### 1.1 하이브리드 VRAM 프로파일
*   **초경량 라우터 및 단순 응답용 (SLM)**: `Qwen-2.5-1.5B-Instruct-Q8_0` (고화질 8-bit 양자화 적용으로 추론 정확도 방어, VRAM **1.8GB** 점유)
*   **고난도 추론 및 제어용 (LLM)**: `Qwen-2.5-7B-Instruct-GPTQ-Int4` (경량화 4-bit 양자화 적용, VRAM **4.8GB** 점유)
*   **총 VRAM 요구량**: **약 8.1GB** (시스템 OS 및 디스플레이 드라이버 점유율 포함 시, 12GB GPU 카드에서 3.9GB의 넉넉한 유휴 버퍼를 가집니다. 8GB 카드에서도 스왑 없이 딱 맞게 공존 가능합니다.)

---

## 2. LangGraph 상태 및 다중 모델 라우팅 파이프라인

LangGraph의 각 노드에 서로 다른 LLM 클라이언트 Stub을 직접 맵핑하여 **물리적인 다중 지능 통신망**을 구성합니다.

```mermaid
graph TD
    Start([사용자 요청 발화]) --> Node_SLM_Router["1. SLM Router Node<br>(Qwen-1.5B: 초고속 의도 분류)"]
    
    Node_SLM_Router --> Branch{의도 판별 결과}
    
    Branch -->|단순 대화 / 기기 상태 조회| Node_SLM_QuickChat["2. SLM Quick Chat Node<br>(Qwen-1.5B: 즉각 응답 생성)"]
    Branch -->|복잡한 다단계 기기 제어| Node_LLM_Control["3. LLM Control Node<br>(Qwen-7B: 정교한 Tool Calling)"]
    
    Node_LLM_Control -->|Tool Call 발생| Node_ToolNode[Tool Execution Node]
    Node_ToolNode -->|Tool 결과 피드백| Node_LLM_Control
    
    Node_LLM_Control -->|제어 완료| Node_SLM_QuickChat
    
    Node_SLM_QuickChat --> End([초고속 스트리밍 자연어 응답])
```

### 2.1 State 스키마 정의
```python
from typing import Annotated, Sequence, TypedDict
from langchain_core.messages import BaseMessage
from langgraph.graph.message import add_messages

class HybridState(TypedDict):
    messages: Annotated[Sequence[BaseMessage], add_messages]
    # "simple_chat" | "state_query" | "complex_control"
    routing_decision: str  
    # 7B 제어 노드가 가공한 도구 제어 상태 원시 데이터
    raw_control_payload: dict
    # 페르소나 제어 필드
    tone_and_manner: str
```

### 2.2 노드별 상세 명세

#### ① SLM Router Node (Qwen-1.5B 담당)
*   **역할**: 발화가 들어오는 즉시 의도를 3개로 초고속 분류합니다. (TTFT < 100ms 달성)
*   **분류 조건**:
    *   `simple_chat`: "오늘 날씨 어때?", "고마워", "안녕" 등
    *   `state_query`: "안방 온도 몇 도야?", "거실 불 켜져 있어?" 등
    *   `complex_control`: "거실 불 다 끄고 5분 뒤에 에어컨 켜줘", "더우니까 실내 온도 낮춰줘" 등
*   **동작**: `complex_control`인 경우에만 7B 메인 LLM 노드로 흐름을 넘깁니다. 이 외에는 메인 LLM을 깨우지 않고 1.5B에서 자체 조기 종료(Early Exit)하여 응답 속도를 높입니다.

#### ② LLM Control Node (Qwen-7B 담당)
*   **역할**: 고난도 다단계 기기 제어 요청을 기하학적으로 판단하고 `control_device` 툴을 연쇄적으로 호출하여 집의 물리 상태를 변경합니다.
*   **동작**: 7B 모델의 정밀한 추론을 바탕으로 정확한 node_id와 ep, action 파라미터를 식별하고 실행을 담보합니다.

#### ③ SLM Quick Chat Node (Qwen-1.5B 담당)
*   **역할**: 7B가 남겨둔 `raw_control_payload` 정보를 바탕으로 다정하고 상냥한 어투로 최종 사용자 대답 문장을 빌드 및 요약합니다.
*   **페르소나 템플릿**:
    > [오미의 말투 지침] 
    > 7B 제어기가 남긴 원시 결과 `{raw_control_payload}`를 다정하게 요약해 주세요. 
    > 예: "네! 말씀하신 대로 거실등을 끄고 에어컨을 예약 설정해 두었어요. 😊"

---

## 3. 종합 평가 (장단점)

### 👍 장점
1.  **초고속 응답 속도 (Extreme Low Latency)**: 단순 날씨 확인이나 단발성 의도 분류 시, 가볍고 빠른 1.5B 모델만 작동하므로 사용자 체감 지연 시간이 기존 대비 50% 이상 감소(0.4s ~ 0.8s)합니다.
2.  **연산 효율화 및 전력 절감**: 스마트홈 대화의 약 70~80%를 차지하는 단순 질문 및 확인은 초소형 SLM으로 해결하고, 꼭 필요한 대형 복합 제어 작업에만 7B GPU 파이프라인을 기동하여 연산 자원 낭비를 최소화합니다.
3.  **물리적 작업 분배(Pipeline Separation)**: 대화 품질을 뱉는 엔진(1.5B)과 제어 알고리즘을 수행하는 엔진(7B)이 명확히 격리되어 있어, 어느 한쪽 프롬프트가 오염되거나 꼬일 리스크가 대폭 낮아집니다.

### 👎 단점
1.  **VRAM 한계 위험 근접**: GPU VRAM의 약 80% 이상을 상시 점유하게 되므로, 시스템 백그라운드로 4K CCTV 멀티 카메라 녹화 인코딩 등 무거운 CUDA 작업이 동시에 밀려 들어올 경우 간헐적인 VRAM 부족 현상이나 일시적 성능 저하가 발생할 수 있습니다.
2.  **페르소나 불일치(Persona Splitting) 위험**: 1.5B의 한정된 매개변수 용량으로 인해, 7B가 제공한 제어 맥락의 뉘앙스를 자연어로 완벽하게 포착하지 못하거나 두 모델 간의 말버릇 및 존대 스타일이 정밀하게 일치하지 않아 괴리감이 발생할 수 있습니다.
3.  **다중 엔드포인트 관리 오버헤드**: 로컬 시스템에서 백엔드 드라이버(vLLM/Ollama)를 멀티 포트 또는 다중 인스턴스로 각각 구동하고 헬스체크를 유지해야 하므로 인프라 배포 복잡도가 올라갑니다.
