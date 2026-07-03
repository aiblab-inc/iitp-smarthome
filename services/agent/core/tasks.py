"""tasks (leaf) — 백그라운드 asyncio 태스크 강참조 레지스트리.
core.py 순수 분해(로직 불변). leaf: 다른 core 서브모듈을 import하지 않는다."""
import asyncio


# 백그라운드 태스크 강참조 레지스트리 — asyncio 는 task 를 약참조로만 보유하므로(Python 공식
# 문서 경고), 참조를 저장하지 않은 create_task 는 suspended 상태에서 GC 에 수거될 수 있다(main.py
# _spawn 과 동형 — L3 회귀 가드 참조). core.py 는 main.py 를 import 하지 않으므로(순환 방지)
# 동일 패턴을 자체 보유한다.
_background_tasks: "set[asyncio.Task]" = set()


def _spawn(coro) -> "asyncio.Task":
    """create_task + 강참조 유지(GC 수거 방지). 완료 시 set 에서 자동 제거."""
    task = asyncio.create_task(coro)
    _background_tasks.add(task)
    task.add_done_callback(_background_tasks.discard)
    return task
