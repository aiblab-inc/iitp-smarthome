#!/usr/bin/env python3
"""연구노트 초안 렌더러. entries.py -> research-note.html (A4, 한 항목 한 쪽).

줄바꿈을 여기서 직접 해서 줄 수를 센다(스케치 포함 26~33줄). 범위를 벗어나면 실패한다.
사용: python3 build.py [--sheet 스케치모음.html]
"""
import html, os, random, sys, unicodedata

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from entries import ENTRIES

WIDTH = 30.0            # 한 줄 폭(전각 글자 수 기준)
FIG_LINES = 8           # 스케치가 차지하는 줄 수
MIN_L, MAX_L = 26, 33
CONFIRM_DATE = "2026-11-24"   # 확인일: 실제 확인하는 날짜로 바꾼다


def width(s):
    return sum(1.0 if unicodedata.east_asian_width(c) in "WF" else 0.55 for c in s)


def wrap(text, first="· ", cont="  "):
    out, cur, pre = [], "", first
    for word in text.split(" "):
        cand = (cur + " " + word) if cur else word
        if width(pre + cand) <= WIDTH or not cur:
            cur = cand
        else:
            out.append(pre + cur); pre, cur = cont, word
    out.append(pre + cur)
    return out


# ---------- 아이디어 스케치(손그림 풍) ----------
def sketch(rows, edges, notes, seed):
    rnd = random.Random(seed)
    j = lambda a=1.6: rnd.uniform(-a, a)
    W, H, bh = 680, 168, 40
    top = 6 if len(rows) > 1 else 30
    gap_y = 34
    boxes = []
    for r, labels in enumerate(rows):
        n = len(labels)
        bw = min(210, (W - 14 * (n + 1)) / n)
        space = (W - n * bw) / (n + 1)
        y = top + r * (bh + gap_y)
        for i, raw in enumerate(labels):
            mark, lab = (raw[0], raw[2:]) if raw[:2] in ("o:", "x:", "?:") else ("", raw)
            for ln in lab.split("\n"):
                if width(ln) * 12.5 > bw - 8:
                    raise SystemExit("스케치 라벨이 상자 폭을 넘는다: %r" % ln)
            boxes.append((space + i * (bw + space), y, bw, bh, lab, mark))
    P = ['<svg viewBox="0 0 %d %d" xmlns="http://www.w3.org/2000/svg" role="img">' % (W, H)]

    def wob(x1, y1, x2, y2, sw=1.2, dash=""):
        mx, my = (x1 + x2) / 2 + j(2.5), (y1 + y2) / 2 + j(2.5)
        return ('<path d="M%.1f %.1f Q%.1f %.1f %.1f %.1f" fill="none" stroke="#111" stroke-width="%.1f" stroke-linecap="round"%s/>'
                % (x1 + j(), y1 + j(), mx, my, x2 + j(), y2 + j(), sw, ' stroke-dasharray="%s"' % dash if dash else ""))

    def clip(b, tx, ty):
        cx, cy = b[0] + b[2] / 2, b[1] + b[3] / 2
        dx, dy = tx - cx, ty - cy
        s = min((b[2] / 2) / abs(dx) if dx else 1e9, (b[3] / 2) / abs(dy) if dy else 1e9)
        return cx + dx * s, cy + dy * s

    def ccw(p, q, r):
        return (q[0] - p[0]) * (r[1] - p[1]) - (q[1] - p[1]) * (r[0] - p[0])

    segs = []
    for a, b, lab in edges:
        A, B = boxes[a], boxes[b]
        x1, y1 = clip(A, B[0] + B[2] / 2, B[1] + B[3] / 2)
        x2, y2 = clip(B, A[0] + A[2] / 2, A[1] + A[3] / 2)
        for k, o in enumerate(boxes):       # 화살표가 다른 상자를 지나면 실패
            if k in (a, b):
                continue
            for t in range(1, 40):
                px, py = x1 + (x2 - x1) * t / 40, y1 + (y2 - y1) * t / 40
                if o[0] < px < o[0] + o[2] and o[1] < py < o[1] + o[3]:
                    raise SystemExit("화살표 %d->%d 이 상자 %r 를 지난다" % (a, b, o[4]))
        for c, d, R, S in segs:             # 화살표끼리 교차하면 실패
            if not {a, b} & {c, d} and ccw((x1, y1), (x2, y2), R) * ccw((x1, y1), (x2, y2), S) < 0 \
                    and ccw(R, S, (x1, y1)) * ccw(R, S, (x2, y2)) < 0:
                raise SystemExit("화살표 %d->%d 와 %d->%d 가 교차한다" % (a, b, c, d))
        segs.append((a, b, (x1, y1), (x2, y2)))
        P.append(wob(x1, y1, x2, y2))
        L = max(((x2 - x1) ** 2 + (y2 - y1) ** 2) ** 0.5, 1)
        ux, uy = (x2 - x1) / L, (y2 - y1) / L
        for sgn in (1, -1):                 # 열린 화살촉 두 획
            P.append('<path d="M%.1f %.1f L%.1f %.1f" stroke="#111" stroke-width="1.2" stroke-linecap="round"/>'
                     % (x2 - ux * 9 - sgn * uy * 4.5, y2 - uy * 9 + sgn * ux * 4.5, x2, y2))
        if lab:
            if L < 30:
                raise SystemExit("화살표 %d->%d 이 짧아 라벨 %r 이 가려진다" % (a, b, lab))
            P.append('<text x="%.1f" y="%.1f" class="el">%s</text>' % ((x1 + x2) / 2, (y1 + y2) / 2 - 3, html.escape(lab)))

    for x, y, bw, bh_, lab, mark in boxes:
        dash = "5 4" if mark in ("x", "?") else ""
        sw = 2.0 if mark == "o" else 1.2
        P.append('<rect x="%.1f" y="%.1f" width="%.1f" height="%d" fill="#fff" stroke="none"/>' % (x, y, bw, bh_))
        for _ in range(1 if dash else 2):   # 겹쳐 그린 손그림 테두리
            c = [(x + j(), y + j()), (x + bw + j(), y + j()), (x + bw + j(), y + bh_ + j()), (x + j(), y + bh_ + j())]
            for k in range(4):
                P.append(wob(c[k][0], c[k][1], c[(k + 1) % 4][0], c[(k + 1) % 4][1], sw, dash))
        lines = lab.split("\n")
        y0 = y + bh_ / 2 - (len(lines) - 1) * 7.5 + 4.5
        for k, ln in enumerate(lines):
            P.append('<text x="%.1f" y="%.1f" class="bl">%s</text>' % (x + bw / 2, y0 + k * 15, html.escape(ln)))
        if mark == "x":                     # 기각안: 사선으로 지움
            P.append(wob(x + 6, y + bh_ - 5, x + bw - 6, y + 5, 1.0))
        tag = {"o": "채택", "x": "기각", "?": "미결 ?"}.get(mark)
        if tag:
            P.append('<text x="%.1f" y="%.1f" class="tg">%s</text>' % (x + bw - 2, y + bh_ + 12, tag))

    ny = H - 6 - (len(notes) - 1) * 16
    for k, nt in enumerate(notes):
        P.append('<text x="30" y="%.1f" class="nt">※ %s</text>' % (ny + k * 16, html.escape(nt)))
    P.append("</svg>")
    return "".join(P)


# ---------- 쪽 ----------
def page(e):
    L = [("head", "1. 주요 사항")]
    for m in e["main"]:
        L += [("t", x) for x in wrap(m)]
    if e.get("sketch"):
        L.append(("fig", sketch(*e["sketch"], seed=e["no"])))
        L.append(("cap", "스케치. %s" % e["cap"]))
    L.append(("head", "2. 쟁점 사항"))
    for m in e["issues"]:
        L += [("t", x) for x in wrap(m)]
    n = sum(FIG_LINES if k == "fig" else 1 for k, _ in L)
    body = ['<div class="fig">%s</div>' % t if k == "fig" else '<div class="ln %s">%s</div>' % (k, html.escape(t))
            for k, t in L]
    body += ['<div class="ln"></div>'] * (MAX_L - n)
    head = ('<table class="hd">'
            '<tr><th>과제명</th><td colspan="3"></td><th>쪽</th><td class="c">%d</td></tr>'
            '<tr><th>제목</th><td colspan="5" class="tt">%s</td></tr>'
            '<tr><th>일자</th><td>%s</td><th>확인일</th><td colspan="3">%s</td></tr>'
            '<tr><th>작성자</th><td>%s (잠정) &nbsp; 서명:</td><th>확인자</th><td colspan="3">서명:</td></tr></table>'
            % (e["no"], html.escape(e["title"]), html.escape(e["date"]), CONFIRM_DATE, html.escape(e["author"])))
    return n, '<section class="pg">%s<div class="body">%s</div></section>' % (head, "".join(body))


CSS = """
@page { size: A4; margin: 0; }
* { box-sizing: border-box; }
body { margin: 0; background: #ddd; font-family: "Apple SD Gothic Neo", "Malgun Gothic", "Noto Sans KR", sans-serif; color: #000; }
.pg { width: 210mm; height: 297mm; padding: 12mm 15mm 10mm; background: #fff; margin: 6mm auto; page-break-after: always; overflow: hidden; }
.hd { width: 100%; border-collapse: collapse; font-size: 9.5pt; margin-bottom: 3mm; }
.hd th, .hd td { border: 0.3mm solid #000; padding: 1mm 2mm; height: 7mm; }
.hd th { width: 17mm; background: #eee; font-weight: 600; text-align: center; }
.hd td.c { width: 16mm; text-align: center; }
.hd td.tt { font-weight: 700; font-size: 11pt; }
.body { border-top: 0.3mm solid #000; }
.ln { height: 7.2mm; line-height: 7.2mm; border-bottom: 0.15mm solid #999; font-size: 10.5pt; white-space: pre; overflow: hidden; padding-left: 1.5mm; }
.ln.head { font-weight: 700; }
.ln.cap { text-align: center; font-size: 9.5pt; }
.fig { height: 57.6mm; border-bottom: 0.15mm solid #999; padding: 1.5mm 6mm; }
.fig svg { width: 100%; height: 100%; }
.bl { font-size: 12.5px; text-anchor: middle; }
.el { font-size: 11px; text-anchor: middle; paint-order: stroke; stroke: #fff; stroke-width: 4px; }
.tg { font-size: 10.5px; text-anchor: end; font-style: italic; }
.nt { font-size: 11.5px; font-style: italic; }
@media print { body { background: #fff; } .pg { margin: 0; } }
"""


def main():
    here = os.path.dirname(os.path.abspath(__file__))
    pages, bad = [], []
    for e in ENTRIES:
        n, h = page(e)
        ok = MIN_L <= n <= MAX_L
        print("#%-2d %s %d줄 %s" % (e["no"], "스케치" if e.get("sketch") else "------", n, "" if ok else "<-- 범위 밖"))
        if not ok:
            bad.append(e["no"])
        pages.append(h)
    out = os.path.join(here, "research-note.html")
    with open(out, "w", encoding="utf-8") as f:
        f.write('<!doctype html><html lang="ko"><meta charset="utf-8"><title>연구노트 초안</title><style>%s</style><body>%s</body></html>'
                % (CSS, "".join(pages)))
    print("pages:", len(pages), "->", out)
    if len(sys.argv) > 2 and sys.argv[1] == "--sheet":
        cells = "".join('<div><b>#%d</b>%s</div>' % (e["no"], sketch(*e["sketch"], seed=e["no"])) for e in ENTRIES if e.get("sketch"))
        with open(sys.argv[2], "w", encoding="utf-8") as f:
            f.write('<meta charset="utf-8"><style>%s body{background:#fff;display:grid;grid-template-columns:1fr 1fr 1fr;gap:10px;font-size:11px}'
                    'svg{width:100%%;border:1px solid #ccc}</style>%s' % (CSS, cells))
    if bad:
        sys.exit("줄 수 범위 밖: %s" % bad)


if __name__ == "__main__":
    main()
