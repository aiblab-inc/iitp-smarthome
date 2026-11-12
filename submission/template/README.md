# 제출 문서 Word 템플릿

`OMNI-TEMPLATE.docx` — FIMS 시스템 설계서(FIMS-DE01) 양식을 따른 표지·문서 정보·개정 이력·목차·헤더/푸터 틀. 본문은 비어 있고, 타 문서의 내용·인명·그림은 제거했다.

- 사용: `python3 ../build_docx.py <문서.md> <출력.docx> --doc-no OMNI-DE01 --title "..." --subtitle "..." --title-en "..." --date YYYY-MM-DD [--mermaid-png 그림.png ...]`
- 값이 비어 있는 곳(`[소속]`·`[작성자]`·`[QA검토자]`·`[승인자]`·`[날짜]`·`[문서관리자]`)은 Word 에서 직접 채운다.
- 목차·그림 목차·헤더 쪽수는 필드다. Word 에서 열 때 갱신 프롬프트에 "예".
- 문서번호: `OMNI-DE01` 시스템 설계서 · `DE02` 인터페이스·데이터 · `DE03` AI Agent · `DE04` 보안 · `TR01` 시험 결과서 · `RP01` 구현 현황 보고서.
- 템플릿에는 AIBLab 로고와 "무단 전재/복사금지(AIBLab Proprietary)" 푸터가 들어 있다.
