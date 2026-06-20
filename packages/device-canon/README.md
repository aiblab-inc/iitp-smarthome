# device-canon — Matter device_type 정본 canon

`device-types.json` — Matter `device_type_id → {en, ko}` 공유 정적 canon.
설계 정본: `DESIGN.md` **D25 §25.4**.

## 용도

- **agent(Python)**: `reg[node:ep].device_type`(숫자) → canon 조회로 `en`(LLM 추론)·`ko`(UI 응답) 동시 획득.
- **UI**: 동일 파일 로드로 한글 타입명 표시.

두 소비자 모두 빌드 단계 없이 이 경로의 `.json`을 직접 로드한다.

## 키 공간 주의 (D25 §25.1)

키 = **`device_type_id`** (10진 문자열). **cluster_id 공간이 아니다.**
예: `259` = `OnOffLightSwitch`(device_type)이며, agent cluster-map의 stale `259`(WindowCovering cluster, 정본 `258`)와 **무관**하다.
이 파일의 `259`를 cluster 버그로 오인해 고치지 말 것.

## 조회 규약

```python
canon = json.load(open(".../device-types.json"))
entry = canon["types"].get(str(device_type))   # reg device_type 은 int → str 변환 필수
```

canon-miss(미지의 device_type)는 숫자 ID/일반 라벨로 graceful degrade (matter가 이름을 싣지 않으므로 영문 폴백 없음).

## 명칭 출처·재생성

- **`en`** = matter.js 표준 model SSOT 미러 — matter 런타임 명칭과 동일 출처라 일치 보장.
  - 출처: `~/Documents/matter.js/packages/model/src/standard/elements/*-device.element.ts`
- **`ko`** = OmniHub 수기 작성. 미번역 시 `en` 폴백.

matter.js 버전 갱신 시 `en`만 재생성(아래)하고 `ko`는 보존한다:

```bash
# en 재추출(검증용) — 변경분만 device-types.json 의 en 에 반영, ko 는 손대지 않는다.
python3 - <<'PY'
import glob, re
src = "<matter.js>/packages/model/src/standard/elements"
for f in glob.glob(src + "/*.element.ts"):
    txt = open(f).read()
    m = re.search(r'=\s*DeviceType\(\s*\{([^}]*)\}', txt, re.S)
    if not m: continue
    name = re.search(r'name:\s*"([^"]+)"', m.group(1))
    cid  = re.search(r'id:\s*(0x[0-9a-fA-F]+|\d+)', m.group(1))
    if name and cid: print(int(cid.group(1),0), name.group(1))
PY
```

> 현재는 수동 동기화(파일 기본값, D25 §25.4 "가"). 빌드 통합 생성 스크립트는 필요 시 별도 단계.
