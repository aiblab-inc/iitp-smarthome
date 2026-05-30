#!/usr/bin/env python3
import sys
import json
from datetime import datetime
import pytz
from croniter import croniter
from dateutil import parser as date_parser

def parse_rules(rules, tz_name):
    tz = pytz.timezone(tz_name)
    now = datetime.now(tz)
    flat_jobs = []

    for rule in rules:
        rule_id = rule.get("rule_id")
        trigger_events_str = rule.get("trigger_events", "[]")
        
        try:
            triggers = json.loads(trigger_events_str)
        except Exception:
            continue

        for trigger in triggers:
            trigger_type = trigger.get("type")
            if trigger_type == "cron":
                expr = trigger.get("expression")
                if not expr:
                    continue
                try:
                    iter = croniter(expr, now)
                    next_fire = iter.get_next(datetime)
                    flat_jobs.append({
                        "rule_id": rule_id,
                        "type": "cron",
                        "expression": expr,
                        "next_fire_at": next_fire.isoformat()
                    })
                except Exception as e:
                    sys.stderr.write(f"Cron parse error rule={rule_id}: {e}\n")
            
            elif trigger_type == "datetime":
                at_str = trigger.get("at")
                if not at_str:
                    continue
                try:
                    # Parse ISO 8601 datetime
                    dt = date_parser.parse(at_str)
                    # If timezone naive, localize to our configured timezone
                    if dt.tzinfo is None:
                        dt = tz.localize(dt)
                    
                    # Only append if next_fire is in the future
                    if dt > now:
                        flat_jobs.append({
                            "rule_id": rule_id,
                            "type": "datetime",
                            "expression": "",
                            "next_fire_at": dt.isoformat()
                        })
                except Exception as e:
                    sys.stderr.write(f"Datetime parse error rule={rule_id}: {e}\n")

    return flat_jobs

def calculate_next_fire(expr, tz_name, current_time_str):
    tz = pytz.timezone(tz_name)
    current_dt = date_parser.parse(current_time_str)
    if current_dt.tzinfo is None:
        current_dt = tz.localize(current_dt)
    else:
        current_dt = current_dt.astimezone(tz)

    try:
        iter = croniter(expr, current_dt)
        next_fire = iter.get_next(datetime)
        return {"next_fire_at": next_fire.isoformat()}
    except Exception as e:
        return {"error": str(e)}

def main():
    try:
        input_data = json.loads(sys.stdin.read())
    except Exception as e:
        print(json.dumps({"error": f"Invalid STDIN JSON: {e}"}))
        sys.exit(1)

    action = input_data.get("action")
    timezone = input_data.get("timezone", "Asia/Seoul")

    if action == "parse_rules":
        rules = input_data.get("rules", [])
        result = parse_rules(rules, timezone)
        print(json.dumps(result))
    
    elif action == "next_fire":
        expr = input_data.get("cron_expression")
        current_time = input_data.get("current_time")
        if not expr or not current_time:
            print(json.dumps({"error": "Missing expression or current_time"}))
            sys.exit(1)
        result = calculate_next_fire(expr, timezone, current_time)
        print(json.dumps(result))
    
    else:
        print(json.dumps({"error": f"Unknown action: {action}"}))
        sys.exit(1)

if __name__ == "__main__":
    main()
