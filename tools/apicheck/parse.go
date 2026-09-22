// NCP 공식 API 문서(`*.md`)에서 slug·제목·태그·엔드포인트를 뽑는다.
//
// 문서 구조는 규칙적이다: YAML frontmatter 다음에 `## 요청` 절의 `| 메서드 | URI |` 표가 온다.
// 표가 없는 페이지는 개요·릴리스노트 같은 설명 문서다.

package main

import (
	"regexp"
	"strings"
)

type Page struct {
	Slug   string
	Kind   string // "endpoint" — 메서드/URI 표가 있다 / "doc" — 설명 문서
	Tags   string
	Title  string
	Method string
	URI    string
	Host   string

	// 아래 둘은 문서에서 오지 않는다. Service 는 services.tsv 판정 결과이고, Digest 는
	// 커밋하지 않는 기준선에서 읽어 온 이전 지문이다.
	Service string
	Digest  string
}

var (
	frontmatterKey = regexp.MustCompile(`(?m)^(title|slug|tags|updated):\s*(.*)$`)
	methodHeader   = regexp.MustCompile(`^\|\s*메서드\s*\|\s*URI\s*\|`)
	tableDivider   = regexp.MustCompile(`^\|[\s:|-]+\|$`)
	curlHost       = regexp.MustCompile(`curl[^\n]*?(https?://[^/'"\s]+)`)
)

// 문서에 섞여 있는 보이지 않는 문자들. `management-subaccount-suspendrole` 의 URI 에는
// `/api/v1/roles` 와 `/{roleNo}` 사이에 U+200B 가 박혀 있다 — 걷어내지 않으면 구현과
// 영원히 대조되지 않는다.
//
// 코드포인트를 숫자로 적는다. 이 문자들을 소스에 직접 넣으면 보이지 않아 다음 사람이
// 편집 중에 잃어버리고, 잃어버려도 컴파일은 된다.
const (
	zeroWidthSpace     = 0x200B
	zeroWidthNonJoiner = 0x200C
	zeroWidthJoiner    = 0x200D
	zeroWidthNoBreak   = 0xFEFF // byte order mark
	noBreakSpace       = 0x00A0
	softHyphen         = 0x00AD
)

// stripInvisible 은 위 문자들을 지우고 non-breaking space 는 보통 공백으로 접는다.
func stripInvisible(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case zeroWidthSpace, zeroWidthNonJoiner, zeroWidthJoiner, zeroWidthNoBreak, softHyphen:
			return -1
		case noBreakSpace:
			return ' '
		}
		return r
	}, s)
}

func ParsePage(slug, body string) Page {
	body = stripInvisible(body)
	p := Page{Slug: slug, Kind: "doc"}

	for _, m := range frontmatterKey.FindAllStringSubmatch(body, -1) {
		v := unquote(strings.TrimSpace(m[2]))
		switch m[1] {
		case "title":
			p.Title = v
		case "tags":
			p.Tags = normalizeTags(v)
		}
	}

	methods, uris := methodTable(body)
	if len(uris) > 0 {
		p.Kind = "endpoint"
		p.Method = strings.Join(methods, " ; ")
		p.URI = strings.Join(uris, " ; ")
	}
	p.Host = strings.Join(hosts(body), " ; ")
	return p
}

// methodTable 은 `| 메서드 | URI |` 표의 행들을 읽는다. 리전마다 URI 가 다른 서비스(NKS)는
// 행이 여러 개이고, `GET \| POST` 처럼 한 칸에 메서드가 둘 들어오기도 한다.
func methodTable(body string) (methods, uris []string) {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if !methodHeader.MatchString(strings.TrimSpace(line)) {
			continue
		}
		for _, row := range lines[i+1:] {
			row = strings.TrimSpace(row)
			if !strings.HasPrefix(row, "|") {
				break
			}
			if tableDivider.MatchString(row) {
				continue
			}
			cells := splitRow(row)
			if len(cells) < 2 || cells[0] == "" || cells[1] == "" {
				continue
			}
			methods = appendUnique(methods, normalizeCell(strings.ReplaceAll(cells[0], `\|`, "|")))
			uris = appendUnique(uris, normalizeCell(cells[1]))
		}
		break
	}
	return methods, uris
}

var htmlTag = regexp.MustCompile(`</?[A-Za-z][^>]*>`)

// normalizeCell 은 표 칸의 HTML 잔재를 걷어내고 공백을 접는다.
//
// 문서 사이트가 같은 내용을 어느 때는 `<ul><li>A</li><li>B</li></ul>` 로, 어느 때는 `- A - B`
// 로 렌더한다 — 한 시간 사이에 바뀌는 것을 실측했다(security-kms-* 6개 페이지). 정규화하지
// 않으면 계약이 그대로인데 지문이 달라져 check 가 거짓 경보를 낸다.
func normalizeCell(s string) string {
	s = strings.ReplaceAll(s, "<li>", " - ")
	s = htmlTag.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

// splitRow 는 표 행을 칸으로 쪼갠다. `\|` 는 칸 구분자가 아니라 "또는" 을 뜻하는 이스케이프다.
func splitRow(row string) []string {
	const esc = "\x00"
	row = strings.ReplaceAll(row, `\|`, esc)
	parts := strings.Split(strings.Trim(row, "|"), "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(strings.ReplaceAll(p, esc, `\|`)))
	}
	return out
}

// hosts 는 요청 예시의 curl 에서 host 를 뽑는다. 문서가 host 를 표로 적어 주지 않으므로
// 예시가 유일한 출처다. 리전마다 host 가 다른 서비스는 예시도 여러 개다.
func hosts(body string) []string {
	var out []string
	for _, m := range curlHost.FindAllStringSubmatch(body, -1) {
		host := m[1]
		if strings.Contains(host, "ntruss.com") || strings.Contains(host, "ncloud.com") {
			out = appendUnique(out, host)
		}
	}
	return out
}

func normalizeTags(v string) string {
	v = strings.Trim(v, "[]")
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := unquote(strings.TrimSpace(p)); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, ", ")
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func appendUnique(list []string, v string) []string {
	for _, e := range list {
		if e == v {
			return list
		}
	}
	return append(list, v)
}

// IndexLink 는 llms.txt 의 `- [Title](https://…/docs/<slug>.md)` 한 줄을 읽는다.
var indexLink = regexp.MustCompile(`^- \[(.*?)\]\(https://api\.ncloud-docs\.com/docs/(.+?)\.md\)\s*$`)

func ParseIndex(body string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(body, "\n") {
		if m := indexLink.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			out[m[2]] = m[1]
		}
	}
	return out
}
