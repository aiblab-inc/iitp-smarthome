import requests
import json
import re
import time

AUTH_SERVER_URL = "http://localhost:3000"
MAILPIT_URL = "http://localhost:8025"

# 가상 사용자 데이터 정의 (design/member-profiles.md 기준)
MOCK_USERS = [
    {
        "email": "dad@example.com",
        "password": "Dad1234Password!",
        "name": "아빠",
        "profileData": {
            "birthdate": "1981-06-01",
            "gender": "male",
            "role_in_family": "parent",
            "age_group": "adult",
            "dependency_level": "independent",
            "mobility": "normal",
            "cognitive_level": "normal",
            "chronic_conditions": "[\"고혈압\"]",
            "medications": "[]",
            "preferred_temp_min": 21.0,
            "preferred_temp_max": 24.0,
            "preferred_lux": 150,
            "wake_time": "06:30",
            "sleep_time": "23:00",
            "notification_quiet_start": "23:00",
            "notification_quiet_end": "06:30",
            "emergency_contacts": "[]",
            "primary_space": "space-living"
        }
    },
    {
        "email": "grandma@example.com",
        "password": "Grandma1234Password!",
        "name": "할머니",
        "profileData": {
            "birthdate": "1954-06-01",
            "gender": "female",
            "role_in_family": "grandparent",
            "age_group": "senior",
            "dependency_level": "assisted",
            "mobility": "limited",
            "cognitive_level": "normal",
            "chronic_conditions": "[\"관절염\", \"고혈압\"]",
            "medications": "[]",
            "preferred_temp_min": 23.0,
            "preferred_temp_max": 26.0,
            "preferred_lux": 100,
            "wake_time": "06:00",
            "sleep_time": "22:00",
            "notification_quiet_start": "22:00",
            "notification_quiet_end": "06:00",
            "emergency_contacts": "[]",
            "primary_space": "space-room-main"
        }
    }
]

def get_admin_headers():
    return {
        "x-user-role": "SYSTEM_ADMIN",
        "Content-Type": "application/json"
    }

def get_existing_user(email):
    try:
        url = f"{AUTH_SERVER_URL}/api/admin/users"
        resp = requests.get(url, headers=get_admin_headers())
        if resp.status_code == 200:
            users_data = resp.json().get("data", [])
            for u in users_data:
                if u["email"] == email:
                    return u
    except Exception as e:
        print(f"⚠️ 기존 유저 조회 중 오류 발생: {e}")
    return None

def fetch_otp_from_mailpit(email):
    print(f"📧 Mailpit에서 {email}의 가입 인증 메일 감시 중...")
    for _ in range(5):
        try:
            resp = requests.get(f"{MAILPIT_URL}/api/v1/messages")
            if resp.status_code == 200:
                messages = resp.json().get("messages", [])
                for msg in messages:
                    to_recipients = [r.get("Address", "") for r in msg.get("To", [])]
                    if any(email in r for r in to_recipients):
                        msg_id = msg.get("ID")
                        detail_resp = requests.get(f"{MAILPIT_URL}/api/v1/message/{msg_id}")
                        if detail_resp.status_code == 200:
                            text_body = detail_resp.json().get("Text", "")
                            html_body = detail_resp.json().get("HTML", "")
                            body_content = text_body + html_body
                            
                            match = re.search(r"\b(\d{6})\b", body_content)
                            if match:
                                code = match.group(1)
                                print(f"✨ OTP 코드 발견: {code} (메일 ID: {msg_id})")
                                return code
            time.sleep(1)
        except Exception as e:
            print(f"⚠️ Mailpit 조회 중 오류 발생: {e}")
            time.sleep(1)
    return None

def approve_user(user_id):
    url = f"{AUTH_SERVER_URL}/api/admin/users/{user_id}/approve"
    try:
        resp = requests.post(url, headers=get_admin_headers())
        if resp.status_code == 200:
            print(f"✅ 관리자 사후 승인 완료! (User ID: {user_id})")
            return True
        else:
            print(f"❌ 관리자 승인 실패: {resp.status_code} - {resp.text}")
    except Exception as e:
        print(f"⚠️ 관리자 승인 중 오류 발생: {e}")
    return False

def register_mock_users():
    print("🚀 mockup 가상 사용자 등록 스크립트 구동 🚀")
    print(f"인증 서버 주소: {AUTH_SERVER_URL}")
    print(f"메일 서비스 주소: {MAILPIT_URL}\n")
    
    for mock in MOCK_USERS:
        email = mock["email"]
        name = mock["name"]
        print(f"👤 [{name}] ({email}) 처리 중...")
        
        existing = get_existing_user(email)
        if existing:
            user_id = existing["id"]
            status = existing["status"]
            print(f"ℹ️ 이미 계정이 존재합니다. (상태: {status}, ID: {user_id})")
            if status == "PENDING_ADMIN":
                approve_user(user_id)
            elif status == "PENDING":
                print("⚠️ 인증 대기 중 상태입니다. 가입 프로세스를 진행하지 않고 기존 ID로 승인을 시도합니다.")
                url = f"{AUTH_SERVER_URL}/api/admin/users/{user_id}/status"
                resp = requests.patch(url, headers=get_admin_headers(), json={"status": "ACTIVE"})
                if resp.status_code == 200:
                    print("✅ 관리자 권한으로 강제 ACTIVE 전환 성공!")
                else:
                    print(f"❌ 강제 ACTIVE 전환 실패: {resp.text}")
            elif status == "ACTIVE":
                print("✅ 이미 활성화된 상태입니다.")
            print("-" * 50)
            continue
            
        register_url = f"{AUTH_SERVER_URL}/api/auth/register"
        payload = {
            "email": email,
            "password": mock["password"],
            "name": name,
            "profileData": mock["profileData"]
        }
        
        try:
            resp = requests.post(register_url, json=payload)
            if resp.status_code == 201:
                user_data = resp.json().get("user", {})
                user_id = user_data.get("id")
                print(f"🎉 회원가입 성공! (임시 UUID: {user_id})")
                
                otp_code = fetch_otp_from_mailpit(email)
                if not otp_code:
                    print("❌ OTP 코드를 시간 내에 찾지 못했습니다. 메일 서버를 확인하세요.")
                    print("-" * 50)
                    continue
                    
                verify_url = f"{AUTH_SERVER_URL}/api/auth/verify-email"
                v_resp = requests.post(verify_url, json={"email": email, "code": otp_code})
                
                if v_resp.status_code == 200:
                    print("📧 이메일 인증(verify-email) 성공!")
                    approve_user(user_id)
                else:
                    print(f"❌ 이메일 인증 실패: {v_resp.status_code} - {v_resp.text}")
            else:
                print(f"❌ 회원가입 요청 실패: {resp.status_code} - {resp.text}")
        except Exception as e:
            print(f"⚠️ 네트워크/API 통신 에러 발생: {e}")
        
        print("-" * 50)

    print("\n👑 현재 등록 완료된 사용자 최종 현황:")
    try:
        resp = requests.get(f"{AUTH_SERVER_URL}/api/admin/users", headers=get_admin_headers())
        if resp.status_code == 200:
            users_list = resp.json().get("data", [])
            for u in users_list:
                print(f" - [{u['name']}] ({u['email']}) -> 역할: {u['role']}, 상태: {u['status']}, ID: {u['id']}")
                print(f"   프로필: {json.dumps(u['profileData'], ensure_ascii=False)}")
        else:
            print(f"사용자 현황 조회 실패: {resp.text}")
    except Exception as e:
        print(f"사용자 현황 조회 에러: {e}")

if __name__ == "__main__":
    register_mock_users()
