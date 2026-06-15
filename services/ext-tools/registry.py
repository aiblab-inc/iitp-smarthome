"""AdapterRegistry — method→adapter 라우팅 (svc-ext-tools §4).

manifest tools[] 는 실제 등록된 어댑터만 노출한다(E3 전체 swap). call 은 미등록 method 를
unknown_method 로, 등록 method 는 어댑터 run(검증·deadline 예산·taxonomy)으로 위임한다.
"""
from typing import Dict, List, Any

from errors import UNKNOWN_METHOD


class AdapterRegistry:
    def __init__(self):
        self._adapters: Dict[str, Any] = {}   # method → BaseAdapter
        self._tools: List[Dict[str, Any]] = []  # manifest tools[]

    def register(self, adapter: Any):
        """BaseAdapter 인스턴스 등록 — method·manifest_tool 은 어댑터 자기서술."""
        self._adapters[adapter.method] = adapter
        self._tools.append(adapter.manifest_tool)

    def manifest_tools(self) -> List[Dict[str, Any]]:
        """manifest tools[] — 실제 등록된 어댑터만 노출(E3 전체 swap)."""
        return list(self._tools)

    async def call(self, method: str, args: dict, time_remaining: float | None) -> dict:
        adapter = self._adapters.get(method)
        if adapter is None:
            return {"ok": False, "error": UNKNOWN_METHOD}
        return await adapter.run(args, time_remaining)
