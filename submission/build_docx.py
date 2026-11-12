#!/usr/bin/env python3
"""markdown -> Word(.docx) 빌더 — FIMS 시스템 설계서 양식(표지·문서 정보·개정 이력·헤더/푸터) 템플릿 기반.

사용: build_docx.py <input.md> <output.docx> --doc-no OMNI-DE01   (--template 기본값 = template/OMNI-TEMPLATE.docx)
                    --title "OmniHub 시스템 설계서" --subtitle "..." --title-en "Design of OmniHub System"

표준 라이브러리만 사용한다. 템플릿의 styles/numbering/header/footer/표지 로고는 그대로 쓰고,
본문·목차·문서 정보 값만 교체한다. 목차 쪽수는 Word 에서 필드 갱신(열 때 갱신 프롬프트 → '예')으로 채워진다.
"""
import argparse, os, re, struct, sys, zipfile
from xml.sax.saxutils import escape

PLACE = {"org": "[소속]", "author": "[작성자]", "qa": "[QA검토자]", "approver": "[승인자]", "date": "[날짜]"}
FONT = '<w:rFonts w:ascii="맑은 고딕" w:eastAsia="맑은 고딕" w:hAnsi="맑은 고딕"/>'
EMU_PER_CM = 360000
CONTENT_W_EMU = 5400040  # 15cm = 본문 폭


# ---------- 템플릿 본문 분해 ----------
def split_children(body):
    out, i = [], 0
    while i < len(body):
        m = re.match(r"<w:(p|tbl|sectPr)\b", body[i:])
        if not m:
            raise SystemExit("template parse error at %d: %r" % (i, body[i:i + 60]))
        tag = m.group(1)
        gt = body.index(">", i)
        if body[gt - 1] == "/":
            out.append(body[i:gt + 1]); i = gt + 1; continue
        depth, j = 0, i
        for mm in re.finditer(r"<(/?)w:%s\b[^>]*?(/?)>" % tag, body[i:]):
            if mm.group(2) == "/":
                continue
            depth += -1 if mm.group(1) else 1
            if depth == 0:
                j = i + mm.end(); break
        out.append(body[i:j]); i = j
    return out


def text_of(x):
    return re.sub(r"<[^>]+>", "", re.sub(r"</w:p>", "|", x))


T_RE = re.compile(r"(<w:t(?: [^>]*)?>)([^<]*)(</w:t>)")


def replace_ts(xml, mapping):
    """w:t 를 등장 순서(index)로 치환. mapping: {index: new_text}"""
    cnt = [-1]

    def f(m):
        cnt[0] += 1
        if cnt[0] in mapping:
            return '<w:t xml:space="preserve">%s</w:t>' % escape(mapping[cnt[0]])
        return m.group(0)
    return T_RE.sub(f, xml)


# ---------- 인라인 / 문단 빌더 ----------
def run(text, bold=False, italic=False, code=False, sz=None, color=None):
    rpr = FONT
    if code:
        rpr = '<w:rFonts w:ascii="Consolas" w:eastAsia="맑은 고딕" w:hAnsi="Consolas"/>'
    if bold: rpr += "<w:b/><w:bCs/>"
    if italic: rpr += "<w:i/><w:iCs/>"
    if color: rpr += '<w:color w:val="%s"/>' % color
    if sz: rpr += '<w:sz w:val="%d"/><w:szCs w:val="%d"/>' % (sz, sz)
    if code: rpr += '<w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/>'
    return '<w:r><w:rPr>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r>' % (rpr, escape(text))


INLINE = re.compile(r"(\*\*[^*]+\*\*|`[^`]+`|\*[^*\s][^*]*\*)")


def inline(text, sz=None, bold=False):
    out = []
    for part in INLINE.split(text):
        if not part: continue
        if part.startswith("**"): out.append(run(part[2:-2], bold=True, sz=sz))
        elif part.startswith("`"): out.append(run(part[1:-1], code=True, sz=sz))
        elif part.startswith("*") and len(part) > 2: out.append(run(part[1:-1], italic=True, sz=sz, bold=bold))
        else: out.append(run(part, sz=sz, bold=bold))
    return "".join(out)


def para(inner, style=None, extra=""):
    ppr = (('<w:pStyle w:val="%s"/>' % style) if style else "") + extra
    return "<w:p>%s%s</w:p>" % (("<w:pPr>%s</w:pPr>" % ppr) if ppr else "", inner)


BODY_PPR = '<w:wordWrap/><w:spacing w:before="40" w:after="40" w:line="312" w:lineRule="auto"/><w:ind w:left="60" w:firstLine="200"/>'


def body_p(text):
    return para(inline(text), "afe", BODY_PPR)


def bullet(text, level=1):
    return para(inline(text), "a" if level == 1 else "2", '<w:spacing w:before="20" w:after="20" w:line="312" w:lineRule="auto"/>')


def numbered(n, text):
    return para(run("%s." % n, bold=True) + '<w:r><w:tab/></w:r>' + inline(text), "afe",
                '<w:tabs><w:tab w:val="left" w:pos="560"/></w:tabs><w:spacing w:before="20" w:after="20" w:line="312" w:lineRule="auto"/><w:ind w:left="560" w:hanging="360"/>')


class Doc:
    def __init__(self, media_dir_files):
        self.bm = 9000
        self.headings = []   # (level, number_text, title, bookmark)
        self.figs = []       # (label, caption, bookmark)
        self.h = [0, 0, 0]
        self.fig_n = 0
        self.images = []     # (rid, filename, bytes)
        self.docpr = 100

    # headings
    def heading(self, level, title, numbered_=True):
        self.bm += 1
        name = "_Toc%d" % self.bm
        if numbered_:
            if level == 1:
                self.h = [self.h[0] + 1, 0, 0]; self.fig_n = 0
                num = "%d." % self.h[0]
            else:
                self.h[1] += 1; num = "%d.%d" % (self.h[0], self.h[1])
        else:
            num = ""
            if level == 1: self.fig_n = 0
        self.headings.append((level, num, title, name))
        style = {1: "1", 2: "22"}[level]
        ppr = '<w:pStyle w:val="%s"/>' % style
        if not numbered_:
            ppr += '<w:numPr><w:ilvl w:val="0"/><w:numId w:val="0"/></w:numPr><w:ind w:left="0" w:firstLine="0"/>'
        elif level == 2:
            ppr += '<w:spacing w:before="160" w:after="60"/>'
        inner = '<w:bookmarkStart w:id="%d" w:name="%s"/>%s<w:bookmarkEnd w:id="%d"/>' % (self.bm, name, run(title, bold=True, sz=24 if level == 1 else 22), self.bm)
        return "<w:p><w:pPr>%s</w:pPr>%s</w:p>" % (ppr, inner)

    def add_image(self, path):
        data = open(path, "rb").read()
        w, h = struct.unpack(">II", data[16:24])
        n = len(self.images) + 1
        self.images.append(("rIdImg%d" % n, "docimg%d.png" % n, data))
        return "rIdImg%d" % n, w, h

    def picture(self, path, name, width_emu=CONTENT_W_EMU):
        rid, w, h = self.add_image(path)
        cx = width_emu; cy = int(cx * h / w)
        max_cy = int(19 * EMU_PER_CM)
        if cy > max_cy:
            cx = int(cx * max_cy / cy); cy = max_cy
        self.docpr += 1
        d = ('<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="%d" cy="%d"/>'
             '<wp:docPr id="%d" name="%s" descr="%s"/><wp:cNvGraphicFramePr><a:graphicFrameLocks xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" noChangeAspect="1"/></wp:cNvGraphicFramePr>'
             '<a:graphic xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">'
             '<pic:pic xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:nvPicPr><pic:cNvPr id="%d" name="%s"/><pic:cNvPicPr/></pic:nvPicPr>'
             '<pic:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>'
             '<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>'
             '</a:graphicData></a:graphic></wp:inline></w:drawing></w:r>') % (cx, cy, self.docpr, escape(name), escape(name), self.docpr, escape(name), rid, cx, cy)
        return '<w:p><w:pPr><w:keepNext/><w:jc w:val="center"/></w:pPr>%s</w:p>' % d

    def caption(self, text, appendix=None):
        """caption 스타일 + SEQ 필드(본문) 또는 평문(부록)"""
        self.bm += 1
        name = "_Toc%d" % self.bm
        if appendix:
            self.fig_n += 1
            label = "그림 %s-%d" % (appendix, self.fig_n)
            inner = run(label + " " + text)
            return para(inner, "aa", '<w:ind w:left="500" w:right="500"/>')
        self.fig_n += 1
        label = "그림 %d-%d" % (self.h[0], self.fig_n)
        self.figs.append((label, text, name))

        def fld(instr, cached):
            return ('<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> %s </w:instrText></w:r>'
                    '<w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:rPr><w:noProof/></w:rPr><w:t>%s</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r>') % (instr, cached)
        inner = ('<w:bookmarkStart w:id="%d" w:name="%s"/><w:r><w:t xml:space="preserve">그림 </w:t></w:r>%s<w:r><w:noBreakHyphen/></w:r>%s<w:r><w:t xml:space="preserve"> %s</w:t></w:r><w:bookmarkEnd w:id="%d"/>'
                 % (self.bm, name, fld("STYLEREF 1 \\s", str(self.h[0])), fld("SEQ 그림 \\* ARABIC \\s 1", str(self.fig_n)), escape(text), self.bm))
        return para(inner, "aa", '<w:ind w:left="500" w:right="500"/>')

    def table(self, rows):
        ncol = len(rows[0])
        lens = [max(len(re.sub(r"[*`]", "", r[c])) for r in rows) for c in range(ncol)]
        lens = [min(max(l, 6), 60) for l in lens]
        total = 8300
        ws = [max(int(total * l / sum(lens)), 700) for l in lens]
        grid = "".join('<w:gridCol w:w="%d"/>' % w for w in ws)
        out = ['<w:tbl><w:tblPr><w:tblStyle w:val="af0"/><w:tblW w:w="%d" w:type="dxa"/><w:tblInd w:w="100" w:type="dxa"/><w:tblLayout w:type="fixed"/>'
               '<w:tblCellMar><w:left w:w="80" w:type="dxa"/><w:right w:w="80" w:type="dxa"/></w:tblCellMar><w:tblLook w:val="04A0" w:firstRow="1" w:lastRow="0" w:firstColumn="0" w:lastColumn="0" w:noHBand="0" w:noVBand="1"/></w:tblPr>'
               '<w:tblGrid>%s</w:tblGrid>' % (sum(ws), grid)]
        for ri, r in enumerate(rows):
            trpr = "<w:trPr><w:cantSplit/>%s</w:trPr>" % ("<w:tblHeader/>" if ri == 0 else "")
            cells = []
            for ci, c in enumerate(r):
                shd = '<w:shd w:val="clear" w:color="auto" w:fill="D9D9D9"/>' if ri == 0 else ""
                p = para(inline(c, sz=18, bold=(ri == 0)), None,
                         '<w:spacing w:before="30" w:after="30" w:line="264" w:lineRule="auto"/><w:jc w:val="%s"/>' % ("center" if ri == 0 else "left"))
                cells.append('<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/>%s<w:vAlign w:val="center"/></w:tcPr>%s</w:tc>' % (ws[ci], shd, p))
            out.append("<w:tr>%s%s</w:tr>" % (trpr, "".join(cells)))
        out.append("</w:tbl>")
        return "".join(out) + para("", None, '<w:spacing w:before="0" w:after="60"/>')


# ---------- markdown -> body ----------
def parse_md(md_text, doc, base_dir, mermaid_pngs):
    lines = md_text.split("\n")
    start = next(i for i, l in enumerate(lines) if l.startswith("## 1."))
    out, i, appendix = [], start, False
    mm = 0
    while i < len(lines):
        l = lines[i]
        s = l.strip()
        if not s or s == "---":
            i += 1; continue
        m = re.match(r"^## (.+)$", l)
        if m:
            t = m.group(1).strip()
            if t.startswith("부록"):
                appendix = t.split(".")[0].replace("부록", "").strip()
                out.append(doc.heading(1, t, numbered_=False))
            else:
                appendix = False
                out.append(doc.heading(1, re.sub(r"^\d+\.\s*", "", t)))
            i += 1; continue
        m = re.match(r"^### (.+)$", l)
        if m:
            out.append(doc.heading(2, re.sub(r"^\d+\.\d+\s*", "", m.group(1).strip()), numbered_=not appendix)); i += 1; continue
        if s.startswith("```") and not s.startswith("```mermaid"):
            j = i + 1; blk = []
            while not lines[j].startswith("```"):
                blk.append(lines[j]); j += 1
            for ln in blk:
                out.append(para(run(ln if ln else " ", code=True, sz=16), None,
                                '<w:spacing w:before="0" w:after="0" w:line="240" w:lineRule="auto"/><w:ind w:left="200"/>'))
            out.append(para("", None, '<w:spacing w:before="0" w:after="60"/>'))
            i = j + 1; continue
        if s.startswith("```mermaid"):
            j = i + 1
            while not lines[j].startswith("```"): j += 1
            png = mermaid_pngs[mm]; mm += 1
            cap = ""
            k = j + 1
            while k < len(lines) and not lines[k].strip(): k += 1
            if k < len(lines) and lines[k].startswith("*그림"):
                cap = re.sub(r"^그림\s*\d+\.\s*", "", lines[k].strip().strip("*")); j = k
            out.append(doc.picture(png, "diagram-%d" % mm))
            out.append(doc.caption(cap, appendix=appendix or None))
            i = j + 1; continue
        m = re.match(r"^!\[([^\]]*)\]\(([^)]+)\)", s)
        if m:
            out.append(doc.picture(os.path.normpath(os.path.join(base_dir, m.group(2))), m.group(1), width_emu=int(12 * EMU_PER_CM)))
            out.append(doc.caption(m.group(1), appendix=appendix or None)); i += 1; continue
        if s.startswith("|"):
            rows = []
            while i < len(lines) and lines[i].strip().startswith("|"):
                cells = [c.strip() for c in lines[i].strip().strip("|").split("|")]
                if not all(re.fullmatch(r":?-{2,}:?", c) for c in cells): rows.append(cells)
                i += 1
            out.append(doc.table(rows)); continue
        m = re.match(r"^(\s*)- (.+)$", l)
        if m:
            out.append(bullet(m.group(2), 2 if len(m.group(1)) >= 2 else 1)); i += 1; continue
        m = re.match(r"^(\d+)\. (.+)$", l)
        if m:
            out.append(numbered(m.group(1), m.group(2))); i += 1; continue
        if s.startswith("*") and s.endswith("*") and not s.startswith("**"):
            out.append(para(run(s.strip("*"), italic=True, sz=18), None, '<w:jc w:val="center"/>')); i += 1; continue
        out.append(body_p(s)); i += 1
    return "".join(out)


# ---------- TOC ----------
def toc_block(doc):
    ps = []
    ents = doc.headings
    for idx, (lvl, num, title, bm) in enumerate(ents):
        first = idx == 0
        style = "11" if lvl == 1 else "23"
        pre = ('<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> TOC \\o "1-2" \\h \\z \\u </w:instrText></w:r>'
               '<w:r><w:fldChar w:fldCharType="separate"/></w:r>') if first else ""
        label = (num + "\t" if num else "") + title
        parts = label.split("\t")
        inner = '<w:hyperlink w:anchor="%s" w:history="1">' % bm
        if len(parts) == 2:
            inner += '<w:r><w:t>%s</w:t></w:r><w:r><w:tab/></w:r><w:r><w:t>%s</w:t></w:r>' % (escape(parts[0]), escape(parts[1]))
        else:
            inner += '<w:r><w:t>%s</w:t></w:r>' % escape(parts[0])
        inner += "</w:hyperlink>"
        post = '<w:r><w:fldChar w:fldCharType="end"/></w:r>' if idx == len(ents) - 1 else ""
        ps.append(para(pre + inner + post, style))
    return "".join(ps)


def figtoc_block(doc):
    ps = []
    if not doc.figs:
        return ""
    for idx, (label, cap, bm) in enumerate(doc.figs):
        pre = ('<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText xml:space="preserve"> TOC \\h \\z \\c "그림" </w:instrText></w:r>'
               '<w:r><w:fldChar w:fldCharType="separate"/></w:r>') if idx == 0 else ""
        inner = '<w:hyperlink w:anchor="%s" w:history="1"><w:r><w:t>%s</w:t></w:r></w:hyperlink>' % (bm, escape(label + " " + cap))
        post = '<w:r><w:fldChar w:fldCharType="end"/></w:r>' if idx == len(doc.figs) - 1 else ""
        ps.append(para(pre + inner + post, "ad", '<w:tabs><w:tab w:val="right" w:leader="dot" w:pos="8494"/></w:tabs>'))
    return "".join(ps)


# ---------- 메인 ----------
def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("md"); ap.add_argument("out")
    ap.add_argument("--template", default=os.path.join(os.path.dirname(os.path.abspath(__file__)), "template", "OMNI-TEMPLATE.docx"))
    ap.add_argument("--doc-no", required=True)
    ap.add_argument("--title", required=True)
    ap.add_argument("--subtitle", default="")
    ap.add_argument("--title-en", required=True)
    ap.add_argument("--version", default="1.0")
    ap.add_argument("--date", required=True)
    ap.add_argument("--keywords", default="설계서")
    ap.add_argument("--mermaid-png", action="append", default=[])
    a = ap.parse_args()

    z = zipfile.ZipFile(a.template)
    files = {n: z.read(n) for n in z.namelist()}
    doc_xml = files["word/document.xml"].decode("utf-8")
    bi = doc_xml.index("<w:body>") + 8; be = doc_xml.rindex("</w:body>")
    head, body = doc_xml[:bi], doc_xml[bi:be]
    ch = split_children(body)
    sect = ch[-1]
    assert sect.startswith("<w:sectPr"), "template: last child must be sectPr"

    # --- 본문 생성
    md = open(a.md, encoding="utf-8").read()
    d = Doc({})
    body_xml = parse_md(md, d, os.path.dirname(os.path.abspath(a.md)), a.mermaid_png)

    # --- 표지(0~13) : 제목·부제·소속
    cover = ch[:14]
    cover[3] = replace_ts(cover[3], {0: a.title, 1: "", 2: "", 3: "", 4: ""})
    cover[4] = replace_ts(cover[4], {0: a.subtitle, 1: "", 2: "", 3: ""})
    cover[13] = replace_ts(cover[13], {0: PLACE["org"], 1: ""})
    # ch[14] = ASK 필드(등록일자/변경코드 입력 프롬프트) — 열 때 프롬프트가 뜨므로 빈 문단으로 대체
    ask = '<w:p><w:pPr><w:jc w:val="center"/></w:pPr></w:p>'
    # ch[15] 로고 + 페이지 나눔 + "문서 정보"
    docinfo_title = ch[15]
    # ch[16] 문서 정보 표
    t16 = ch[16]
    m16 = {6: PLACE["org"], 7: PLACE["author"], 8: a.date, 9: "", 10: "", 11: "",
           14: PLACE["org"], 15: "", 16: PLACE["approver"], 17: PLACE["date"],
           19: a.version, 21: a.date, 23: "초판"}
    t16 = replace_ts(t16, m16)
    # ch[17],[18] 빈 문단, ch[19] 개정 이력 제목, ch[20] 개정 이력 표
    t20 = ch[20]
    rows = re.findall(r"<w:tr[ >].*?</w:tr>", t20, flags=re.S)
    hdr = rows[0]
    def cell_like(w, text, jc="center"):
        return ('<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/></w:tcPr><w:p><w:pPr><w:jc w:val="%s"/></w:pPr>%s</w:p></w:tc>'
                % (w, jc, run(text, sz=20) if text else ""))
    widths = [1260, 1432, 3766, 1000, 1000]
    new_row = "<w:tr><w:trPr><w:cantSplit/></w:trPr>%s</w:tr>" % "".join(
        cell_like(w, t, "left" if i == 2 else "center") for i, (w, t) in enumerate(
            zip(widths, [a.version, a.date, "신규 작성", PLACE["author"], PLACE["approver"]])))
    blank = "<w:tr><w:trPr><w:cantSplit/></w:trPr>%s</w:tr>" % "".join(cell_like(w, "") for w in widths)
    t20 = t20.replace("".join(rows), hdr + new_row + blank + blank)
    # ch[21],[22],[23] 빈 문단 (페이지 정리)
    front_mid = ch[17:20]
    # --- 목차
    toc_title = ch[24]
    fig_title_idx = next(n for n, c in enumerate(ch) if text_of(c).strip().startswith("그림 목차"))
    fig_title = ch[fig_title_idx]
    pagebreak = '<w:p><w:r><w:br w:type="page"/></w:r></w:p>'
    toc_xml = toc_title + toc_block(d) + pagebreak + fig_title + figtoc_block(d) + pagebreak

    new_body = ("".join(cover) + ask + docinfo_title + t16 + "".join(front_mid) + t20 + "".join(ch[21:24]) + toc_xml + body_xml + sect)
    files["word/document.xml"] = (head + new_body + doc_xml[be:]).encode("utf-8")

    # --- 헤더/푸터
    h1 = files["word/header1.xml"].decode("utf-8")
    h1 = replace_ts(h1, {5: a.date, 6: "", 7: a.doc_no, 8: a.version})
    files["word/header1.xml"] = h1.encode("utf-8")
    h2 = files["word/header2.xml"].decode("utf-8")
    h2 = replace_ts(h2, {5: a.date, 6: a.doc_no, 7: "", 8: a.version, 15: PLACE["approver"], 17: "[문서관리자]", 20: a.keywords,
                         21: PLACE["author"], 24: a.title, 25: "", 26: "", 27: "", 28: "", 29: a.title_en, 30: ""})
    files["word/header2.xml"] = h2.encode("utf-8")
    prod = a.title.split(" ")[0]
    f1 = replace_ts(files["word/footer1.xml"].decode("utf-8"), {0: a.title, 1: "", 2: ""})
    f2 = replace_ts(files["word/footer2.xml"].decode("utf-8"), {0: a.title, 1: "", 2: "", 3: ""})
    files["word/footer1.xml"] = f1.encode("utf-8"); files["word/footer2.xml"] = f2.encode("utf-8")

    # --- 문서 속성(타 문서 메타 제거)
    core = files["docProps/core.xml"].decode("utf-8")
    core = re.sub(r"<dc:title>.*?</dc:title>", "<dc:title>%s</dc:title>" % escape(a.title), core)
    core = re.sub(r"<dc:subject>.*?</dc:subject>", "<dc:subject>%s</dc:subject>" % escape(a.doc_no), core)
    core = re.sub(r"<dc:creator>.*?</dc:creator>", "<dc:creator>%s</dc:creator>" % PLACE["author"], core)
    core = re.sub(r"<cp:keywords>.*?</cp:keywords>", "<cp:keywords>%s</cp:keywords>" % escape(a.keywords), core)
    core = re.sub(r"<cp:lastModifiedBy>.*?</cp:lastModifiedBy>", "<cp:lastModifiedBy></cp:lastModifiedBy>", core)
    core = re.sub(r"<cp:category>.*?</cp:category>", "<cp:category>%s</cp:category>" % escape(a.doc_no), core)
    core = re.sub(r"(<dcterms:(created|modified)[^>]*>)[^<]*", r"\g<1>%sT00:00:00Z" % a.date, core)
    files["docProps/core.xml"] = core.encode("utf-8")
    app = files["docProps/app.xml"].decode("utf-8")
    app = re.sub(r"<Company>.*?</Company>", "<Company></Company>", app)
    files["docProps/app.xml"] = app.encode("utf-8")

    # --- settings: 열 때 필드(목차·쪽수) 갱신
    st = files["word/settings.xml"].decode("utf-8")
    if "w:updateFields" not in st:
        st = st.replace("<w:hdrShapeDefaults", '<w:updateFields w:val="true"/><w:hdrShapeDefaults', 1)
    files["word/settings.xml"] = st.encode("utf-8")

    # --- 이미지 rel / 미사용 미디어 제거
    rels = files["word/_rels/document.xml.rels"].decode("utf-8")
    keep_media = {"media/image1.png"}  # 로고(헤더에서 사용)
    def drop_img(m):
        return m.group(0) if m.group(1) in keep_media else ""
    rels = re.sub(r'<Relationship [^>]*Type="[^"]*/image"[^>]*Target="([^"]+)"[^>]*/>', drop_img, rels)
    add = "".join('<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/%s"/>' % (rid, fn) for rid, fn, _ in d.images)
    rels = rels.replace("</Relationships>", add + "</Relationships>")
    files["word/_rels/document.xml.rels"] = rels.encode("utf-8")
    for n in list(files):
        if n.startswith("word/media/") and n[len("word/"):] not in keep_media:
            del files[n]
    for rid, fn, data in d.images:
        files["word/media/" + fn] = data
    ct = files["[Content_Types].xml"].decode("utf-8")
    files["[Content_Types].xml"] = ct.encode("utf-8")

    with zipfile.ZipFile(a.out, "w", zipfile.ZIP_DEFLATED) as zo:
        order = ["[Content_Types].xml"] + [n for n in files if n != "[Content_Types].xml"]
        for n in order:
            zo.writestr(n, files[n])
    print(a.out, "headings=%d figures=%d images=%d" % (len(d.headings), len(d.figs), len(d.images)))


if __name__ == "__main__":
    main()
