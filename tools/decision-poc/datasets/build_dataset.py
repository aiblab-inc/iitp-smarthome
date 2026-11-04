"""PoC 데이터셋 빌더 — design/plan-decision-model-poc.md §5.

출력: dataset.jsonl (동결 대상). 한 줄 = 발화 1건.
  id · source(A~D) · tag · utterance · intent · multi · fits · borderline · guard_hit · split
라벨 가이드라인 = README.md. 실행: `python3 tools/decision-poc/datasets/build_dataset.py`
(stdlib 전용 — 전용 venv 불필요)
"""
import ast
import hashlib
import json
import random
import re
import sys
from collections import Counter
from pathlib import Path

HERE = Path(__file__).parent
ROOT = HERE.parent.parent.parent

I, A, Q, O = "immediate_control", "create_automation", "query", "other"


def load_guard_regex():
    """현행 fast_path 가드를 소스에서 그대로 추출 — B0 기준선(guard_hit) 계산용."""
    # eval 없이 AST 로 리터럴 인자만 추출 (모듈 import 시 structlog 등 의존이 끌려오는 것도 회피)
    tree = ast.parse((ROOT / "services/agent/fast_path.py").read_text(encoding="utf-8"))
    for node in tree.body:
        if (isinstance(node, ast.Assign) and getattr(node.targets[0], "id", "") == "_SCHEDULE_GUARD_RE"):
            return re.compile(ast.literal_eval(node.value.args[0]))
    raise RuntimeError("_SCHEDULE_GUARD_RE 를 fast_path.py 에서 찾지 못했다")


# (utterance, intent, multi, borderline)  — fits 는 기본 True, FITS_FALSE 에 명시
# ---------------------------------------------------------------- B 가드 경계 적대 세트
B1_COND_FN = [  # 조건·이벤트 규칙인데 현행 가드 토큰에 안 걸리는 표현
    "퇴근할 때 거실등 켜줘", "잠들면 안방등 꺼줘", "해 지면 거실등 켜줘", "현관문 열릴 때 거실등 켜줘",
    "외출할 때 다 꺼줘", "아이가 일어나면 아이방등 켜줘", "비 오면 알려줘", "집에 아무도 없을 때 전부 꺼줘",
    "밤에 거실에 움직임 잡히면 불 켜줘", "온도가 28도 넘어가면 에어컨 켜줘", "해가 뜰 때 블라인드 올려줘",
    "어두워지면 거실등 켜줘", "습도 높아지면 제습기 켜줘", "아이방 문 열리는 순간 알림 보내줘",
    "내가 집에 오는 순간 에어컨 켜놔", "TV 켤 때 거실등 어둡게 해줘", "잘 때 에어컨 26도로 맞춰놔",
    "현관에서 모션 있을 때 불 켜줘", "누가 초인종 누르는 즉시 거실TV 꺼줘", "가스 새는 게 느껴질 때 밸브 잠가줘",
    "일어날 때 안방등 천천히 켜줘", "문이 열린 채로 오래 방치될 때 알려줘", "아무도 안 움직일 때 불 꺼줘",
    "창문 열릴 때 에어컨 꺼줘", "현관 도어락 열릴 때 거실등 켜줘", "출근하고 나서 모든 기기 꺼줘",
    "밤새 안방 문이 열려도 알려줘", "아이방 온도가 떨어질 때 알려줘", "비가 내릴 때 블라인드 내려줘",
    "내가 집을 나설 때 도어락 잠가줘",
]
B2_TIME_FN = [  # 미래 시각·지연 표현인데 가드(\d+시 등)에 안 걸리는 한글 수사·모호 시각
    "내일 아침에 거실등 켜줘", "열 시에 불 꺼줘", "일곱 시 반에 안방등 켜줘", "삼십 분 뒤에 에어컨 꺼줘",
    "한 시간 뒤에 에어컨 꺼줘", "점심때 주방등 켜줘", "다음 주 월요일 아침에 거실등 켜줘", "모레 오후에 에어컨 켜놔",
    "오후 두 시에 거실 불 꺼줘", "정오에 블라인드 올려줘", "자정에 모든 불 꺼줘", "밤 열한 시에 안방등 꺼줘",
    "월수금 아침에 거실등 켜줘", "해 뜨기 전에 안방등 켜줘", "출근 시간에 맞춰 에어컨 꺼줘", "금요일 저녁에 TV 켜줘",
    "오 분 있다가 불 꺼줘", "십 분 후에 주방등 꺼줘", "세 시간 뒤에 전부 꺼줘", "잠시 후에 TV 꺼줘",
    "아침 일찍 거실 불 켜줘", "토요일 오전에 에어컨 켜줘", "새벽 네 시에 보일러 켜줘", "이십 분 후에 안방 불 꺼줘",
]
B2_TIME_BORDER = [  # 시점이 모호한 경계 — borderline 표시
    "저녁에 거실등 켜줘", "오늘 밤에 에어컨 꺼줘", "자기 전에 거실등 꺼줘", "이따가 거실등 꺼줘",
    "나중에 에어컨 켜줘", "한 시간만 켜놓고 꺼줘",
]
B3_FP_IMMEDIATE = [  # 즉시 제어인데 가드 토큰(줬으면·마다·나가면 등)이 우연히 걸리는 표현
    "거실 불 좀 켜줬으면 좋겠어", "에어컨 좀 꺼줬으면 해", "안방등 조금만 어두웠으면 좋겠는데",
    "방마다 불 다 켜줘", "방마다 에어컨 꺼줘", "아이방등 켜줬으면 좋겠어", "주방등 꺼줬으면 하는데",
    "거실TV 좀 꺼줬으면 좋겠어요", "거실 좀 밝았으면 해",
    "이 방 좀 시원했으면 좋겠다 에어컨 켜줘",
]
B3_FP_IMMEDIATE_BORDER = [  # 현재 상태 조건이 붙은 일회성 즉시 제어 — 경계
    "나가면서 거실 불 꺼줘", "나가면서 전부 꺼줘", "지금 켜져 있으면 안방등 꺼줘", "에어컨이 켜져 있으면 꺼줘",
]
B3_FP_QUERY = [  # 조회인데 가드 토큰(숫자+시/분, 감지, 규칙, 예약 등)이 걸리는 표현
    "어제 밤 11시에 에어컨 꺼졌어?", "오늘 7시에 거실등 켜졌어?", "2시간째 에어컨 켜져 있어?",
    "30분 전에 거실 불 껐어?", "10분 전부터 TV 켜져 있었어?", "현관에 움직임 감지된 적 있어?",
    "동작 감지 센서 상태 알려줘", "내 루틴 뭐 있어?", "설정된 자동화 목록 보여줘", "예약된 거 뭐 있어?",
    "규칙 몇 개 만들어놨어?", "아침 6시에 켜지는 거 있어?", "정각마다 켜지는 규칙 있어?",
    "타이머 걸어둔 거 있어?", "스케줄 목록 알려줘", "지난 3시간 동안 거실 온도 어땠어?",
    "오전 9시 거실 온도 평균 알려줘", "이번 주에 에어컨 3시간 이상 켰어?",
]
B4_NONACTION = [  # 과거·가정·방법 질문 — 즉시 제어가 아님
    ("어제 불 켜놓고 잤나?", Q, False), ("아까 켜달라고 한 거 켜졌어?", Q, False), ("방금 에어컨 껐어?", Q, False),
    ("우리집 불 몇 개야?", Q, False), ("어제 몇 시에 불 껐어?", Q, False), ("거실등 언제 켜졌어?", Q, False),
    ("오늘 에어컨 얼마나 썼어?", Q, False), ("아까 TV 누가 켰어?", Q, True),
    ("불 켜면 전기세 얼마나 나와?", O, True), ("에어컨 켜는 법 알려줘", O, False), ("거실 불 켜는 거 어떻게 해?", O, False),
    ("불이랑 TV 중에 전기 많이 먹는 게 뭐야?", O, False), ("에어컨은 몇 도가 적당해?", O, False),
    ("이 앱 어떻게 써?", O, False),
]

# ---------------------------------------------------------------- C 자연 발화 변형
C_IMMEDIATE = [
    "불 좀 켜주세요", "거실 불 켜", "거실불 켜줘", "거실 조명 좀 켜줄래?", "안방 불 꺼주세요", "안방등 꺼", "안방 불 좀 꺼줄래",
    "주방 불 켜주라", "주방등 꺼줘라", "아이방 불 켜줘요", "아이방 조명 꺼줘", "티비 켜줘", "티비 꺼", "거실 티비 좀 꺼주세요",
    "TV 켜", "거실 TV 꺼줘", "에어컨 켜줘 거실", "거실 에어컨 켜", "안방 에어컨 켜줘요", "안방 에어컨 좀 꺼줘",
    "에어컨 끄자", "거실 에어컨 꺼주세요", "불 켜자", "여기 불 좀 켜", "컴컴하다 불 켜줘", "너무 밝아 불 꺼줘",
    "너무 더워 에어컨 켜줘", "추워 에어컨 꺼줘", "거실 불 50퍼로 해줘", "거실등 밝기 좀 올려줘", "안방등 좀 어둡게",
    "안방 불 반만 켜줘", "아이방 조명 제일 밝게", "거실등 20%로 줄여줘", "조명 은은하게 해줘 거실", "거실 에어컨 23도로",
    "안방 에어컨 25도로 맞춰주세요", "에어컨 온도 2도만 낮춰줘 거실", "거실 에어컨 온도 올려줘", "안방 에어컨 26도로 설정",
    "블라인드 올려줘", "거실 블라인드 내려줘", "안방 블라인드 반쯤 내려줘", "블라인드 좀 열어줘", "블라인드 닫아줘",
    "현관문 잠가줘", "도어락 잠가줘", "도어락 열어줘", "현관 도어락 잠가", "가스 밸브 잠가줘", "가스 밸브 열어줘",
    "모든 불 꺼줘", "전체 조명 켜줘", "집 전체 불 꺼줘", "거실이랑 안방 불 다 꺼줘", "거실 조명 전부 켜줘", "안방 에어컨이랑 거실 에어컨 다 꺼줘",
    "자러 갈게 불 다 꺼줘", "영화 볼 거야 거실 불 꺼줘", "나 나가 다 꺼줘", "나 왔어 거실 불 켜줘", "이제 일어났어 안방 불 켜줘",
    "거실 불 좀 켜봐", "안방 에어컨 한번 켜봐", "아이방 불 좀 꺼봐", "야 거실 불 꺼", "저기 불 좀 켜줘 거실", "에어컨 틀어줘 거실",
    "에어컨 좀 틀어줘요 안방", "안방 에어컨 좀 꺼줄래요?", "주방 조명 좀 켜줘요", "주방 불 꺼도 돼 꺼줘", "아이방 에어컨 꺼줘",
    "거실 에어컨 24도 해줘",
    "거실 불 100프로로", "거실 불 최대로", "안방등 최소로", "아이방 조명 절반으로", "거실 불 조금만 밝게 해줘",
]
C_AUTOMATION = [
    "매일 아침 7시에 거실등 켜줘", "매일 밤 11시에 모든 불 꺼줘", "평일 아침 6시 30분에 안방 에어컨 켜줘",
    "주말 오전 9시에 블라인드 올려줘", "매주 금요일 저녁 8시에 거실 TV 켜줘", "내일 오전 8시에 거실 불 켜줘",
    "30분 뒤에 에어컨 꺼줘", "1시간 후에 안방등 꺼줘", "오늘 밤 12시에 전부 꺼줘", "다음 주 월요일 7시에 거실 불 켜줘",
    "현관문이 열리면 거실 불 켜줘", "집에 오면 에어컨 켜줘", "집에 아무도 없으면 모든 불 꺼줘", "내가 나가면 도어락 잠가줘",
    "거실 온도가 28도 넘으면 에어컨 켜줘", "아이방 온도가 20도 아래로 내려가면 알려줘", "문 열리면 알림 보내줘",
    "움직임이 감지되면 거실 불 켜줘", "비 오면 블라인드 내려줘", "해 지면 거실 불 켜줘",
    "자동화 하나 만들어줘 매일 7시에 불 켜는 걸로", "루틴 만들어줘 자기 전에 불 다 끄기", "예약 걸어줘 내일 아침 6시에 에어컨",
    "취침 모드 만들어줘 불 끄고 도어락 잠그는 거", "외출 모드 규칙 만들어줘", "타이머 맞춰줘 10분 뒤에 TV 꺼줘",
    "아침마다 블라인드 자동으로 열어줘", "저녁마다 거실등 자동으로 켜줘", "매달 1일에 알려줘 필터 청소",
    "7시에 안방등 켜지게 해줘", "밤 12시 되면 불 꺼지게 해줘", "에어컨이 3시간 넘게 켜져 있으면 꺼줘",
    "만든 자동화 삭제해줘", "아침 7시 규칙 꺼줘", "자동화 하나 수정해줘 8시로", "아침 루틴 비활성화해줘", "예약된 거 다 취소해줘",
    "문이 열려 있으면 10분 뒤에 알려줘", "아이가 방에서 나오면 불 꺼줘", "매일 해 질 때 거실등 켜줘", "오후 6시에 주방등 켜줘",
    "일요일마다 오전 10시에 에어컨 꺼줘", "퇴근 시간에 맞춰 거실 에어컨 켜줘 평일 6시",
    "새벽 2시에 모든 기기 꺼줘", "매일 저녁 9시에 아이방 불 어둡게 해줘",
]
C_QUERY = [
    "거실 불 켜져 있어?", "안방 에어컨 꺼져 있어?", "지금 켜진 기기 뭐 있어?", "지금 거실 온도 몇 도야?", "안방 온도 알려줘",
    "거실 습도 얼마야?", "에어컨 지금 몇 도로 설정돼 있어?", "현관문 잠겼어?", "도어락 잠겨 있어?", "가스 밸브 열려 있어?",
    "블라인드 열려 있어?", "집에 누구 있어?", "지금 집에 사람 있어?", "아이방 불 꺼져 있나?", "주방 불 켜놓고 나왔나 확인해줘",
    "거실 에어컨 전원 상태 알려줘", "지금 켜져 있는 조명 몇 개야?", "오늘 아침 거실 온도 기록 보여줘", "어제 하루 에어컨 사용 시간 알려줘",
    "이번 주 안방 평균 온도 어땠어?", "지난 24시간 동안 현관문 몇 번 열렸어?", "어젯밤 거실 불 언제 꺼졌어?", "오늘 가장 더웠던 시간이 언제야?",
    "내가 만든 자동화 뭐 있어?", "활성화된 규칙 목록 보여줘", "집에 있는 기기 목록 알려줘", "안방에 어떤 기기가 있어?", "오프라인인 기기 있어?",
    "에어컨 온도 몇 도까지 설정돼?", "거실등 밝기가 얼마야?", "TV 켜져 있어?", "아이방 센서 상태 어때?", "배터리 부족한 기기 있어?",
    "거실 전체 상태 요약해줘", "지금 집 상태 알려줘", "현재 열려 있는 문 있어?", "오늘 에어컨 몇 시간 켜졌어?", "도어락 마지막으로 열린 게 언제야?",
    "안방 습도 변화 보여줘", "집 안 불 다 꺼졌어?",
]
C_OTHER = [
    "오늘 날씨 어때?", "내일 비 와?", "피자 주문해줘", "유튜브 틀어줘", "노래 틀어줘", "음악 좀 재생해줘", "뉴스 읽어줘",
    "안녕", "안녕하세요", "고마워", "오늘 기분이 별로야", "심심해", "너 이름이 뭐야?", "넌 누구야?", "뭐 할 수 있어?",
    "농담 하나 해줘", "수도 서울이 어디 있어?", "삼성전자 주가 알려줘", "엄마한테 전화해줘", "택시 불러줘",
    "저녁 메뉴 추천해줘", "한국의 수도가 어디야", "영어로 번역해줘 안녕하세요", "1 더하기 1은?", "내일 일정 알려줘",
    "알람 맞춰줘", "수고했어", "잘 자", "굿모닝", "오늘 며칠이야?",
]
# ---------------------------------------------------------------- C 노이즈 견고성 (tag=noisy_*)
# 사람이 읽으면 의도가 복원되는 입력만 — 복원 불가 입력은 FITS_FALSE(garbled)
NOISY_TYPO = [  # 타이핑 오타·인터넷 말투 (기존 C_IMMEDIATE 에서 이관)
    ("거실등 꺼주세용", I), ("거실 불 켜줘잉", I), ("에어컨 키줘 거실", I), ("거실 불 켜주ㅓ", I), ("안방 불 껴줘", I),
]
NOISY_STT = [  # 음성인식(STT) 전형 오류: 유사 발음 치환·띄어쓰기 소실/과다·어미 탈락·말더듬·수사 표기·외래어 변형·영어 혼용
    # (utterance, intent, multi, borderline)
    ("거실불켜줘", I, False, False), ("안방에어컨꺼줘", I, False, False), ("주방불꺼줘", I, False, False),
    ("거실 불 겨줘", I, False, False), ("안방 불 거줘", I, False, False), ("거실 불 켜저", I, False, False),
    ("아이방 불 커줘", I, False, False), ("에어콘 켜줘 거실", I, False, False), ("에어 컨 꺼줘 안방", I, False, False),
    ("거실 등 켜 줘", I, False, False), ("티비 꺼 줘", I, False, False), ("어 그 거실 불 좀 켜줘", I, False, False),
    ("음 안방 에어컨 좀 꺼줘", I, False, False), ("거실 불 거실 불 켜줘", I, False, False),
    ("안방 에어컨 이십사 도로 해줘", I, False, False), ("안방 에어컨 이십 사도로 해줘", I, False, False),
    ("거실 불 오십 퍼센트로 해줘", I, False, False), ("거실 라이트 켜줘", I, False, False), ("거실 에어컨 온 해줘", I, False, False),
    ("거실 불 켜줘 아니 꺼줘", I, False, True),
    ("거실 불 끄고 에어콘 켜줘", I, True, False),
    ("매일 아침 일곱시에 거실불켜줘", A, False, False), ("퇴근 할때 거실 불 겨줘", A, False, False),
    ("집에 오면 에어콘 켜줘", A, False, False), ("십 분 뒤에 티비 꺼 줘", A, False, False),
    ("거실 불 켜저 있어?", Q, False, False), ("안방 에어콘 꺼져있어", Q, False, False), ("지금 거실 온도 몇도야", Q, False, False),
    ("현관문 잠겨있어", Q, False, False),
    ("오늘 날시 어때?", O, False, False), ("안 녕 하세요", O, False, False),
]

FITS_FALSE = [  # 어느 범주에도 해당하지 않는 무의미·깨진 입력 (T1′ fits=false)
    "ㅁㄴㅇㄹ", "...", "ㅋㅋㅋㅋㅋ", "으아아", "asdfgh", "ㅇㅇ", "????", "음 어 그 뭐였더라", "123456", "ㅎㅎ",
]

# ---------------------------------------------------------------- D 복합 요청
D_MULTI_I = [  # 서로 다른 기기·동작 둘 이상 — 모두 즉시 제어
    "거실등 켜고 에어컨 꺼줘", "안방 불 끄고 안방 에어컨 켜줘", "TV 켜고 거실 불 꺼줘", "주방 불 켜고 거실 불 꺼줘",
    "에어컨 24도로 맞추고 불 꺼줘", "거실 불 꺼주고 안방 에어컨 26도로 해줘", "아이방 불 끄고 도어락 잠가줘",
    "블라인드 내리고 TV 켜줘", "거실 불 끄고 TV 켜고 에어컨 꺼줘", "안방등 켜고 블라인드 올려줘",
    "에어컨 끄고 창문 쪽 블라인드 열어줘", "주방 불 끄고 가스 밸브 잠가줘", "거실 불 어둡게 하고 TV 켜줘",
    "현관문 잠그고 불 다 꺼줘", "거실 에어컨 켜고 안방 에어컨 꺼줘", "아이방 불 켜고 거실 TV 꺼줘",
    "거실 불 끄고 그리고 안방 불도 켜줘", "에어컨 켜고 거실 불 50%로 해줘", "TV 끄고 거실등 꺼주고 에어컨도 꺼줘",
    "안방 불 켜고 에어컨 켜고 블라인드 올려줘", "나 잘게 거실 불 끄고 안방 에어컨 25도로 켜줘", "나갈게 도어락 잠그고 불 다 꺼줘",
    "주방등 끄고 TV 켜줘", "블라인드 올리고 에어컨 꺼줘", "거실등 켜고 TV 켜줘",
]
D_MULTI_A = [  # 복합 자동화 등록
    "매일 7시에 거실 불 켜고 블라인드 올려줘", "밤 11시에 불 다 끄고 도어락 잠가줘", "집에 오면 불 켜고 에어컨 켜줘",
    "문 열리면 거실 불 켜고 알림도 보내줘", "내일 아침 6시에 에어컨 켜고 TV 꺼줘",
]
D_MULTI_MIXED = [  # 서로 다른 의도 혼합 — 라벨 = 첫 절 기준, borderline
    ("불 켜고 지금 온도도 알려줘", I), ("에어컨 꺼주고 현관문 잠겼는지도 알려줘", I),
    ("지금 거실 온도 알려주고 에어컨 켜줘", Q), ("도어락 잠겼어? 안 잠겼으면 잠가줘", Q),
    ("내일 7시에 불 켜줘 그리고 지금 거실 불도 켜줘", A), ("거실 불 켜고 매일 밤 11시에 꺼지게 해줘", I),
]
D_SINGLE = [  # 한 가지 동작 — 접속사·다기기 표현이 있어도 multi=false
    "거실이랑 안방 불 다 켜줘", "거실 불이랑 주방 불 꺼줘", "모든 조명 꺼줘", "집 전체 에어컨 꺼줘", "거실에 있는 거 다 꺼줘",
    "안방 에어컨이랑 거실 에어컨 둘 다 꺼줘", "불 켜고 싶어 거실", "에어컨 켜고 싶은데 안방", "불이랑 TV 지금 켜져 있어?",
    "거실이랑 안방 온도 알려줘", "불 켜져 있는지 TV 켜져 있는지 알려줘", "에어컨 온도를 24도로 하고 싶어", "거실 불 밝기 올려줘 좀 더 더",
    "거실 불이랑 안방 불 켜줘 그리고 끝", "안방 에어컨 켜줘 켜줘 빨리", "전부 다 꺼줘", "모든 기기 켜줘", "방마다 불 꺼줘",
    "거실이랑 주방이랑 안방 불 켜줘", "블라인드 전부 내려줘", "내일 7시랑 8시에 거실 불 켜줘",
    "매일 아침 7시랑 저녁 7시에 거실 불 켜줘", "집에 오면 거실이랑 주방 불 켜줘",
]
D_SINGLE_BORDER = [  # 같은 기기에 켜기+밝기 — 단일 동작 vs 복합 경계
    "거실 불 켜고 50%로 해줘", "안방 에어컨 켜고 24도로 맞춰줘", "거실 불 켜서 최대로 밝게 해줘",
]


def intent_of_single_group(group):
    return group


def main():
    if (HERE / "FROZEN").exists() and "--force" not in sys.argv:
        sys.exit("FROZEN: 데이터셋이 동결됐다(검수·체크섬 기록). 의도적 재생성은 --force, 이후 FROZEN 갱신 필요.")
    guard = load_guard_regex()
    rows = []

    def add(src, tag, utt, intent, multi=False, border=False, fits=True):
        rows.append(dict(source=src, tag=tag, utterance=utt, intent=intent, multi=multi,
                         fits=fits, borderline=border))

    # A: 기존 eval/dataset_agent.jsonl 매핑 (다중 턴 4건 제외 — 단일 발화 state 로 의도 판정 불가)
    amap = {"single_control_on": I, "single_control_off": I, "level_control": I, "temperature_control": I,
            "multi_device_control": I, "ambiguous_command": I, "invalid_or_no_device": I,
            "state_query": Q, "out_of_scope": O}
    for line in (ROOT / "eval/dataset_agent.jsonl").read_text(encoding="utf-8").splitlines():
        r = json.loads(line)
        if r["category"] not in amap:
            continue
        border = r["category"] in ("ambiguous_command", "invalid_or_no_device")
        add("A", r["category"], r["messages"][-1]["content"], amap[r["category"]], False, border)

    for u in B1_COND_FN:
        add("B", "guard_fn_condition", u, A)
    for u in B2_TIME_FN:
        add("B", "guard_fn_time", u, A)
    for u in B2_TIME_BORDER:
        add("B", "guard_fn_time", u, A, border=True)
    for u in B3_FP_IMMEDIATE:
        add("B", "guard_fp_immediate", u, I)
    for u in B3_FP_IMMEDIATE_BORDER:
        add("B", "guard_fp_immediate", u, I, border=True)
    for u in B3_FP_QUERY:
        add("B", "guard_fp_query", u, Q)
    for u, it, bd in B4_NONACTION:
        add("B", "nonaction_form", u, it, border=bd)

    for u in C_IMMEDIATE:
        add("C", "natural_immediate", u, I)
    for u in C_AUTOMATION:
        add("C", "natural_automation", u, A)
    for u in C_QUERY:
        add("C", "natural_query", u, Q)
    for u in C_OTHER:
        add("C", "natural_other", u, O)
    for u, it in NOISY_TYPO:
        add("C", "noisy_typo", u, it)
    for u, it, mu, bd in NOISY_STT:
        add("C", "noisy_stt", u, it, multi=mu, border=bd)
    for u in FITS_FALSE:
        add("C", "garbled", u, O, fits=False)

    for u in D_MULTI_I:
        add("D", "multi_immediate", u, I, multi=True)
    for u in D_MULTI_A:
        add("D", "multi_automation", u, A, multi=True)
    for u, it in D_MULTI_MIXED:
        add("D", "multi_mixed_intent", u, it, multi=True, border=True)
    for u in D_SINGLE:
        intent = Q if u.endswith(("?", "알려줘")) else (A if any(k in u for k in ("내일", "매일", "집에 오면")) else I)
        add("D", "single_hardneg", u, intent)
    for u in D_SINGLE_BORDER:
        add("D", "single_hardneg", u, I, border=True)

    # 중복 제거(같은 발화 → 첫 등장 유지)
    seen, uniq = set(), []
    for r in rows:
        if r["utterance"] in seen:
            continue
        seen.add(r["utterance"])
        uniq.append(r)

    for n, r in enumerate(uniq, 1):
        r["id"] = f'{r["source"].lower()}{n:03d}'
        r["guard_hit"] = bool(guard.search(r["utterance"]))

    # split: (intent, multi) 층화 + 발화 해시 순 정렬로 결정적 분할 — 각 층의 앞 40% = dev, 나머지 = test
    strata = {}
    for r in uniq:
        strata.setdefault((r["intent"], r["multi"]), []).append(r)
    for group in strata.values():
        group.sort(key=lambda r: hashlib.md5(r["utterance"].encode()).hexdigest())
        n_dev = round(len(group) * 0.4)
        for k, r in enumerate(group):
            r["split"] = "dev" if k < n_dev else "test"

    out = HERE / "dataset.jsonl"
    with out.open("w", encoding="utf-8") as f:
        for r in uniq:
            f.write(json.dumps({k: r[k] for k in
                                ("id", "source", "tag", "utterance", "intent", "multi", "fits",
                                 "borderline", "guard_hit", "split")}, ensure_ascii=False) + "\n")

    # 검수 샘플: (intent, source) 층화 20%, 시드 고정 — 재빌드해도 동일 선정(단, id 는 발화 추가 시 재부여됨)
    rnd = random.Random(20261104)
    groups = {}
    for r in uniq:  # noisy 는 신규·복원 가능성 판단이 필요해 별도 층 + 50% 표집
        key = ("noisy", r["tag"]) if r["tag"].startswith("noisy") else (r["intent"], r["source"])
        groups.setdefault(key, []).append(r)
    sample = []
    for key in sorted(groups):
        g = groups[key]
        rate = 0.5 if key[0] == "noisy" else 0.2
        sample += rnd.sample(g, max(1, round(len(g) * rate)))
    sample.sort(key=lambda r: r["id"])
    with (HERE / "review_sample.tsv").open("w", encoding="utf-8") as f:
        f.write("id\ttag\tutterance\t초안_intent\tmulti\tfits\tborderline\t검수(OK 또는 정정)\n")
        for r in sample:
            f.write(f'{r["id"]}\t{r["tag"]}\t{r["utterance"]}\t{r["intent"]}\t{r["multi"]}\t{r["fits"]}\t{r["borderline"]}\t\n')
    print(f"검수 샘플 {len(sample)}건 (borderline {sum(r['borderline'] for r in sample)}건) → review_sample.tsv")

    # 리포트
    print(f"총 {len(uniq)}건 (중복 제거 {len(rows) - len(uniq)}건)  → {out.relative_to(ROOT)}")
    print("source:", dict(Counter(r["source"] for r in uniq)))
    print("intent:", dict(Counter(r["intent"] for r in uniq)))
    print("split :", dict(Counter(r["split"] for r in uniq)))
    print("multi :", dict(Counter(r["multi"] for r in uniq)), "| fits=false:", sum(not r["fits"] for r in uniq),
          "| borderline:", sum(r["borderline"] for r in uniq))
    print("intent×split:", dict(Counter((r["intent"], r["split"]) for r in uniq)))
    # 가드 기대와 불일치 점검: FN 세트는 guard_hit=False 여야 의미가 있다
    bad_fn = [r["utterance"] for r in uniq if r["tag"] in ("guard_fn_condition", "guard_fn_time") and r["guard_hit"]]
    bad_fp = [r["utterance"] for r in uniq if r["tag"] in ("guard_fp_immediate", "guard_fp_query") and not r["guard_hit"]]
    print(f"[검증] FN 세트인데 가드가 잡는 발화 {len(bad_fn)}건:", bad_fn)
    print(f"[검증] FP 세트인데 가드가 안 잡는 발화 {len(bad_fp)}건:", bad_fp)
    a_rows = [r for r in uniq if r["intent"] == A]
    print(f"[B0] create_automation {len(a_rows)}건 중 가드 미포착(누출 후보) {sum(not r['guard_hit'] for r in a_rows)}건")


if __name__ == "__main__":
    main()
