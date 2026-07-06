"""core 패키지 공개 표면 — core.py 단일모듈과 import 호환(순수 분해).
소비자(main.py·fast_path·control_cl·test_*)는 `import core` / `from core import X` 무변경."""
from core.grpc_targets import (
    get_runtime_dir, resolve_grpc_target, grpc_bind_target, is_uds_target, uds_path, health_key,
    SQLITE_DB_PATH, DUCKDB_PATH, LOCAL_TZ, HEALTH_TTL, HEALTH_INTERVAL,
)
from core.tasks import _spawn, _background_tasks
from core.matter_io import _build_invoke_params, _build_write_value, _set_write_value
from core.home_context import HomeContext, CLUSTER_NAMES, read_ext_state
from core.automation_engine import AutomationEngine
from core.agent_core import (
    AgentCore, ChatState, AutomationState,
    set_global_agent_core, _get_global_agent_core,
    _validate_trigger_events, _validate_direct_commands, _insert_automation_rule, _validate_rrule_str,
    make_ext_tool, _build_ext_tool_message, _ext_retriable, _struct_to_pydict, _tool_sig, _prior_tool_sigs,
    _TIME_TRIGGER_TYPES, _AUDIENCES_PREFIX,
)
from core.analysis import AnalysisGraph
