import os
import sys
import time
import json
import sqlite3
import asyncio
import uuid
import grpc
from datetime import datetime
import redis.asyncio as aioredis
from google.protobuf.struct_pb2 import Struct

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "../../packages/shared-py")))

from omnihub_shared.proto import agent_pb2, agent_pb2_grpc
from omnihub_shared.proto import events_pb2
from omnihub_shared.logger import configure, get_logger, bind_trace, clear_trace

from core import (
    HomeContext,
    AutomationEngine,
    AgentCore,
    set_global_agent_core,
    SQLITE_DB_PATH,
    DUCKDB_PATH,
    get_runtime_dir
)

log = get_logger("agent")

RUNTIME_DIR = get_runtime_dir()
AGENT_SOCKET = os.path.join(RUNTIME_DIR, "agent-grpc.sock")
REDIS_SOCKET = os.path.join(RUNTIME_DIR, "redis.sock")

class AgentServiceServicer(agent_pb2_grpc.AgentServiceServicer):
    def __init__(self, core: AgentCore):
        self.core = core

    async def Chat(self, request, context):
        # Extract trace IDs propagated by Gateway via gRPC metadata
        metadata = dict(context.invocation_metadata())
        request_id = metadata.get("x-request-id", f"req-{int(time.time())}")
        correlation_id = metadata.get("x-correlation-id", request_id)
        bind_trace(request_id, correlation_id)

        try:
            message = request.message
            session_id = request.session_id
            user = request.user

            log.info("Chat requested",
                     session_id=session_id,
                     user_id=user.id,
                     user_role=user.role,
                     message=message)

            # 1. Update SQLite Session metadata (concurrency safe)
            try:
                conn = sqlite3.connect(SQLITE_DB_PATH)
                conn.execute(
                    "INSERT OR REPLACE INTO sessions (thread_id, user_id, created_at, updated_at) VALUES (?, ?, ?, ?);",
                    (session_id, user.id, datetime.utcnow().isoformat(), datetime.utcnow().isoformat())
                )
                conn.commit()
                conn.close()
            except Exception as e:
                log.error("Failed to update SQLite session metadata", err=str(e))

            # 2. Run LangGraph chat graph with Streaming (astream_events)
            config = {"configurable": {"thread_id": session_id}}
            from langchain_core.messages import HumanMessage
            
            log.info("Running LangGraph chat_graph stream", thread_id=session_id)
            
            # gRPC Server Streaming을 통해 LLM 스트림 토큰을 실시간으로 클라이언트에 중계 (R12)
            has_sent_tokens = False
            async for event in self.core.chat_graph.astream_events(
                {"messages": [HumanMessage(content=message)], "tool_call_count": 0},
                config,
                version="v1"
            ):
                kind = event["event"]
                # LLM 토큰 수신 시 실시간 yield
                if kind == "on_chat_model_stream":
                    content = event["data"]["chunk"].content
                    if content:
                        has_sent_tokens = True
                        yield agent_pb2.ChatStreamResponse(
                            req_id=request_id,
                            token=content
                        )

            # 만어 하나 아무 토큰도 나가지 않았을 경우 대체 조치
            if not has_sent_tokens:
                yield agent_pb2.ChatStreamResponse(
                    req_id=request_id,
                    token="네, 요청하신 내용을 처리 완료하였습니다."
                )

            # done = True 마커 반환하여 스트림 채널 정상 종료 고지
            yield agent_pb2.ChatStreamResponse(req_id=request_id, done=True)

        except Exception as e:
            log.error("Error occurred in Chat stream handler", err=str(e))
            yield agent_pb2.ChatStreamResponse(
                req_id=request_id,
                token=f"[시스템 에러] 요청 처리 중 예외 발생: {str(e)}"
            )
            yield agent_pb2.ChatStreamResponse(req_id=request_id, done=True)
        finally:
            clear_trace()

    async def GetScheduledRules(self, request, context):
        metadata = dict(context.invocation_metadata())
        request_id = metadata.get("x-request-id", "")
        correlation_id = metadata.get("x-correlation-id", request_id)
        bind_trace(request_id, correlation_id)

        try:
            log.info("GetScheduledRules called by scheduler")
            
            rules_list = []
            try:
                conn = sqlite3.connect(SQLITE_DB_PATH)
                cursor = conn.cursor()
                cursor.execute("SELECT id, trigger_events FROM automation_rules WHERE enabled = 1;")
                rows = cursor.fetchall()
                for r in rows:
                    rules_list.append(
                        agent_pb2.ScheduledRule(
                            rule_id=r[0],
                            trigger_events=r[1] # raw JSON string
                        )
                    )
                conn.close()
            except Exception as e:
                log.error("Failed to load scheduled rules from SQLite", err=str(e))

            # 만약 아무 룰도 등록되어 있지 않은 경우를 위한 기본 Mockup 자동화 룰
            if not rules_list:
                rules_list.append(
                    agent_pb2.ScheduledRule(
                        rule_id="rule-eco-saver",
                        trigger_events='[{"type":"cron", "expression":"*/5 * * * *"}]'
                    )
                )

            return agent_pb2.ScheduledRulesResponse(rules=rules_list)
        finally:
            clear_trace()

    async def ListAutomationRules(self, request, context):
        try:
            conn = sqlite3.connect(SQLITE_DB_PATH)
            cursor = conn.cursor()
            cursor.execute(
                "SELECT id, name, trigger_events, action, enabled, source, created_at, updated_at "
                "FROM automation_rules ORDER BY created_at DESC;"
            )
            rows = cursor.fetchall()
            conn.close()
            rules = [
                agent_pb2.AutomationRuleMsg(
                    rule_id=r[0], name=r[1], trigger_events=r[2], action=r[3],
                    enabled=bool(r[4]), source=r[5], created_at=r[6], updated_at=r[7]
                ) for r in rows
            ]
            return agent_pb2.ListAutomationRulesResponse(rules=rules)
        except Exception as e:
            log.error("ListAutomationRules failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))

    async def CreateAutomationRule(self, request, context):
        rule_id = f"rule-{uuid.uuid4().hex[:8]}"
        now = datetime.utcnow().isoformat()
        trigger_events = request.trigger_events or "[]"
        try:
            conn = sqlite3.connect(SQLITE_DB_PATH)
            conn.execute(
                "INSERT INTO automation_rules (id, name, trigger_events, action, enabled, source, created_at, updated_at) "
                "VALUES (?, ?, ?, ?, 1, 'user', ?, ?);",
                (rule_id, request.name, trigger_events, request.action, now, now)
            )
            conn.commit()
            conn.close()
        except Exception as e:
            log.error("CreateAutomationRule failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        try:
            await self.core.home.redis_client.publish("omnihub:event:agent:rules_updated", "rules_updated")
        except Exception as e:
            log.warn("Failed to publish rules_updated", err=str(e))
        return agent_pb2.AutomationRuleMsg(
            rule_id=rule_id, name=request.name, trigger_events=trigger_events,
            action=request.action, enabled=True, source="user", created_at=now, updated_at=now
        )

    async def ToggleAutomationRule(self, request, context):
        now = datetime.utcnow().isoformat()
        try:
            conn = sqlite3.connect(SQLITE_DB_PATH)
            conn.execute(
                "UPDATE automation_rules SET enabled = ?, updated_at = ? WHERE id = ?;",
                (1 if request.enabled else 0, now, request.rule_id)
            )
            conn.commit()
            cursor = conn.cursor()
            cursor.execute(
                "SELECT id, name, trigger_events, action, enabled, source, created_at, updated_at "
                "FROM automation_rules WHERE id = ?;", (request.rule_id,)
            )
            row = cursor.fetchone()
            conn.close()
        except Exception as e:
            log.error("ToggleAutomationRule failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        if not row:
            await context.abort(grpc.StatusCode.NOT_FOUND, f"Rule {request.rule_id} not found")
        try:
            await self.core.home.redis_client.publish("omnihub:event:agent:rules_updated", "rules_updated")
        except Exception as e:
            log.warn("Failed to publish rules_updated", err=str(e))
        return agent_pb2.AutomationRuleMsg(
            rule_id=row[0], name=row[1], trigger_events=row[2], action=row[3],
            enabled=bool(row[4]), source=row[5], created_at=row[6], updated_at=row[7]
        )

    async def DeleteAutomationRule(self, request, context):
        try:
            conn = sqlite3.connect(SQLITE_DB_PATH)
            conn.execute("DELETE FROM automation_rules WHERE id = ?;", (request.rule_id,))
            conn.commit()
            conn.close()
        except Exception as e:
            log.error("DeleteAutomationRule failed", err=str(e))
            await context.abort(grpc.StatusCode.INTERNAL, str(e))
        try:
            await self.core.home.redis_client.publish("omnihub:event:agent:rules_updated", "rules_updated")
        except Exception as e:
            log.warn("Failed to publish rules_updated", err=str(e))
        return agent_pb2.DeleteAutomationRuleResponse(ok=True)


async def run_automation_rule(rule: dict, trigger: dict):
    """지정된 자동화 룰의 액션을 stateless하게 LangGraph LLM을 통해 기동 (temperature=0.0) (R06)"""
    log.info("Stateless execution of automation action", rule_id=rule["id"], action=rule["action"])
    
    # 1. global core singleton 획득
    from core import _get_global_agent_core
    core = _get_global_agent_core()
    if not core:
        log.error("Global AgentCore is not initialized, cannot run automation")
        return

    triggered_at = datetime.utcnow()
    result_status = "success"

    try:
        from langchain_core.messages import HumanMessage
        # automation_graph: Stateless (MemorySaver 없음), temperature=0.0
        response = await core.automation_graph.ainvoke(
            {"messages": [HumanMessage(content=f"다음 자동화 명령을 즉각 실행하세요: {rule['action']}")], "tool_call_count": 0},
        )
        
        # AI 응답 파싱
        ai_reply = response["messages"][-1].content
        log.info("Automation rule execution completed", rule_id=rule["id"], reply=ai_reply)

    except Exception as e:
        log.error("Critical error running automation action", rule_id=rule["id"], err=str(e))
        ai_reply = f"에러: {str(e)}"
        result_status = "failed"

    # SQLite execution_history에 결과 기록
    try:
        conn = sqlite3.connect(SQLITE_DB_PATH)
        conn.execute(
            "INSERT INTO execution_history (id, rule_id, triggered_by, executed_at, result) VALUES (?, ?, ?, ?, ?);",
            (
                f"exec-{rule['id']}-{int(time.time())}",
                rule["id"],
                trigger.get("type", "sensor"),
                triggered_at.isoformat(),
                f"[{result_status}] {ai_reply}"
            )
        )
        conn.commit()
        conn.close()
    except Exception as e:
        log.error("Failed to write execution history to SQLite", err=str(e))


async def start_redis_subscription(home: HomeContext, engine: AutomationEngine):
    """제어망 Redis의 비동기 이벤트를 무한 구독(SUBSCRIBE)하고 실시간 동기화/자동화 처리"""
    while True:
        try:
            if os.path.exists(REDIS_SOCKET):
                log.info("Connecting to Control Redis Pub/Sub via UDS", socket=REDIS_SOCKET)
                redis = aioredis.Redis(unix_socket_path=REDIS_SOCKET)
            else:
                log.warn("Redis UDS not found, falling back to TCP Pub/Sub", socket=REDIS_SOCKET)
                redis = aioredis.Redis(host="127.0.0.1", port=6379)

            pubsub = redis.pubsub()
            await pubsub.subscribe(
                "omnihub:event:gateway:profile_updated",
                "omnihub:event:matter:attribute_changed",
                "omnihub:event:matter:catalog",
                "omnihub:event:matter:node_removed",
                "omnihub:event:weather:current_updated",
                "omnihub:event:service:manifest",
                "omnihub:event:scheduler:trigger_fired"
            )

            log.info("Successfully subscribed to all Core control/sensor events")

            async for message in pubsub.listen():
                if message["type"] != "message":
                    continue
                
                channel = message["channel"].decode("utf-8")
                payload = message["data"]

                # 1. Gateway Profile Updated
                if channel == "omnihub:event:gateway:profile_updated":
                    log.info("Profile update event received, running self-heal...")
                    asyncio.create_task(home.self_heal())

                # 2. Matter Attribute Changed (Sensor or Control changes)
                elif channel == "omnihub:event:matter:attribute_changed":
                    event = events_pb2.AttributeChangedEvent()
                    try:
                        event.ParseFromString(payload)
                        # oneof 값 추출
                        val_field = event.WhichOneof("value")
                        if val_field == "bool_val":
                            val = str(event.bool_val).lower()
                        elif val_field == "int32_val":
                            val = str(event.int32_val)
                        elif val_field == "double_val":
                            val = str(event.double_val)
                        else:
                            val = ""

                        # HomeContext 인메모리 캐시 갱신 및 DuckDB 영속 기록 (triggered_by 전파)
                        home.update_device_state(
                            event.node_id,
                            event.ep,
                            event.cl,
                            event.attribute,
                            val,
                            event.triggered_by
                        )

                        # AutomationEngine 자동화 판단 실행
                        asyncio.create_task(
                            engine.evaluate(
                                event.node_id,
                                event.ep,
                                event.cl,
                                event.attribute,
                                val
                            )
                        )
                    except Exception as e:
                        log.error("Failed to parse AttributeChangedEvent Protobuf", err=str(e))

                # 3. Matter Catalog Unassigned New Device
                elif channel == "omnihub:event:matter:catalog":
                    log.info("Catalog unassigned device event received, refreshing HomeContext...")
                    asyncio.create_task(home.self_heal())

                # 4. Matter Node Removed
                elif channel == "omnihub:event:matter:node_removed":
                    event = events_pb2.NodeRemovedEvent()
                    try:
                        event.ParseFromString(payload)
                        log.info("Node removed event received", node_id=event.node_id)
                        # Remove from memory state
                        for key in list(home.devices.keys()):
                            if key[0] == event.node_id:
                                del home.devices[key]
                    except Exception as e:
                        log.error("Failed to parse NodeRemovedEvent", err=str(e))

                # 5. Weather Extension Updated
                elif channel == "omnihub:event:weather:current_updated":
                    event = events_pb2.WeatherCurrentEvent()
                    try:
                        event.ParseFromString(payload)
                        # extensions["weather"] 데이터 바인딩
                        home.extensions["weather"] = {
                            "current": {
                                "temp": event.temp,
                                "sky": event.condition,
                                "wind_mps": event.wind_mps
                            }
                        }
                        log.info("Weather current state updated successfully", temp=event.temp, cond=event.condition)
                    except Exception as e:
                        log.error("Failed to parse WeatherCurrentEvent", err=str(e))

                # 6. Service Extension Manifest Registered
                elif channel == "omnihub:event:service:manifest":
                    service_name = payload.decode("utf-8")
                    log.info("Service manifest registered", service_name=service_name)
                    # Redis omnihub:services 해시에서 manifest를 리로드하여 extensions 갱신
                    try:
                        manifest_str = await redis.hget("omnihub:services", service_name)
                        if manifest_str:
                            home.extensions[service_name] = json.loads(manifest_str)
                            log.info("Service manifest loaded into extensions memory cache", service=service_name)
                    except Exception as e:
                        log.error("Failed to load extension manifest", service=service_name, err=str(e))

                # 7. Scheduler Trigger Fired (시간 기반 자동화 트리거 수신) (D14/D15)
                elif channel == "omnihub:event:scheduler:trigger_fired":
                    event = events_pb2.TriggerFiredEvent()
                    try:
                        event.ParseFromString(payload)
                        log.info("Time trigger fired by Scheduler", rule_id=event.rule_id, triggered_by=event.triggered_by)
                        
                        # SQLite에서 룰 찾아서 기동
                        try:
                            conn = sqlite3.connect(SQLITE_DB_PATH)
                            cursor = conn.cursor()
                            cursor.execute("SELECT id, name, trigger_events, action FROM automation_rules WHERE id = ? AND enabled = 1;", (event.rule_id,))
                            row = cursor.fetchone()
                            conn.close()

                            if row:
                                rule = {
                                    "id": row[0],
                                    "name": row[1],
                                    "trigger_events": json.loads(row[2]),
                                    "action": row[3]
                                }
                                # Cooldown check: 60s 고정 Cooldown
                                if engine._is_cooldown(rule["id"]):
                                    log.info("Time-based rule skipped due to 60s cooldown", rule_id=rule["id"])
                                    continue
                                
                                engine._update_cooldown(rule["id"])
                                trigger_dict = {"type": event.triggered_by}
                                asyncio.create_task(run_automation_rule(rule, trigger_dict))
                        except Exception as ex:
                            log.error("Failed to execute rule on scheduler trigger_fired", rule_id=event.rule_id, err=str(ex))
                    except Exception as e:
                        log.error("Failed to parse TriggerFiredEvent Protobuf", err=str(e))

        except Exception as e:
            log.error("Connection error in Redis Pub/Sub subscription loop, retrying in 5 seconds...", err=str(e))
            await asyncio.sleep(5.0)


async def serve():
    configure()

    # 1. Initialize databases
    from db import init_databases
    init_databases()

    # 2. Setup Redis Connection
    if os.path.exists(REDIS_SOCKET):
        log.info("Connecting to Core Control Redis via UDS", socket=REDIS_SOCKET)
        redis_client = aioredis.Redis(unix_socket_path=REDIS_SOCKET)
    else:
        log.warn("Redis UDS not found, falling back to localhost TCP", socket=REDIS_SOCKET)
        redis_client = aioredis.Redis(host="127.0.0.1", port=6379)

    # 3. Initialize HomeContext & AutomationEngine
    home = HomeContext(redis_client)
    await home.init_grpc_stubs()
    
    # 4. Self-Heal initially to construct the profile
    await home.self_heal()

    # 5. Initialize Agent Core & LangGraph
    agent_core = AgentCore(home)
    set_global_agent_core(agent_core)

    engine = AutomationEngine(home, run_automation_rule)

    # 6. Start background Redis subscription event loop
    asyncio.create_task(start_redis_subscription(home, engine))

    # 7. Start Async gRPC Server over UDS
    server = grpc.aio.server()
    agent_pb2_grpc.add_AgentServiceServicer_to_server(
        AgentServiceServicer(agent_core),
        server
    )

    if os.path.exists(AGENT_SOCKET):
        try:
            os.unlink(AGENT_SOCKET)
            log.info("Obsolete gRPC socket removed", socket=AGENT_SOCKET)
        except OSError as e:
            log.error("Failed to remove obsolete gRPC socket", socket=AGENT_SOCKET, err=str(e))
            sys.exit(1)

    socket_dir = os.path.dirname(AGENT_SOCKET)
    os.makedirs(socket_dir, exist_ok=True)

    server.add_insecure_port(f"unix:{AGENT_SOCKET}")
    await server.start()
    log.info("Async gRPC Agent Service started", socket=AGENT_SOCKET)

    # UDS 소켓 0770 권한 부여 (보안 사양 준수 R04/D9)
    try:
        os.chmod(AGENT_SOCKET, 0o770)
        log.info("gRPC Socket permissions set to 0770", socket=AGENT_SOCKET)
    except Exception as e:
        log.warn("Failed to set gRPC socket permissions, this is expected in non-posix or restricted runtimes", err=str(e))

    try:
        await server.wait_for_termination()
    except KeyboardInterrupt:
        await server.stop(0)


if __name__ == "__main__":
    # Run the asyncio event loop
    try:
        asyncio.run(serve())
    except KeyboardInterrupt:
        log.info("Agent Service stopped by User")
