// Global Edge (CDN) — signature v2 계열이고 host 에 path prefix 가 없어 서명은 공통 클라이언트 그대로다.
//
// 응답 봉투는 이 repo 에서 세 번째 형태다. VPC 는 `{action}Response`, Secret Manager 는
// `{ code, data }`, 여기는 `{ code, message, result }` 다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/edge-overview
// 범위·리스크: docs/plans/2026-08-12-global-edge-plan.md
//
// 미검증 경계: 퍼지와 lifecycle(start/stop/rm)은 실호출로 확인하지 않았다. 삭제는 되돌릴 수 없고
// 정지는 서비스를 끊으며 퍼지는 실제로 캐시를 비우기 때문이다. 테스트가 요청 형태까지는
// 고정하지만, 서버가 그 요청을 받아들이는지는 아직 아무도 확인하지 않았다.

package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	edgeHost    = "https://edge.apigw.ntruss.com"
	edgeTimeout = 20 * time.Second
)

type Edge struct {
	c    *Client
	host string
}

func NewEdge(c *Client) *Edge { return &Edge{c: c, host: edgeHost} }

// call — 성공 판정에 검사가 두 개 필요하다. 실패 응답은 `{ error: {...} }` 만 오고
// code/message/result 가 통째로 없다. 성공 응답에는 error 가 없고 code 가 '0000' 이다.
//
// code 를 HTTP 상태코드처럼 읽으면 안 된다 — 인증 실패의 code 는 '200' 이라(edge-overview
// §응답 상태 코드) 상태코드 네임스페이스와 값이 겹친다.
//
// 서비스 고유 실패는 4xx 로도 온다 — 없는 인증서 슬롯은 403 + `{ code: "0032", message }` 다.
// 그래서 code 검사를 HTTP 검사 앞에 끼운다.
func (s *Edge) call(ctx context.Context, method, path string, body any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, edgeTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, method, path, body)
	if err != nil {
		return nil, err
	}
	if err := gatewayError(r); err != nil {
		return nil, err
	}
	m, _ := r.JSON.(map[string]any)
	code := Str(m, "code")
	if code != "" && code != "0000" {
		return nil, &APIError{Raw: strings.TrimSpace(code + " " + Str(m, "message"))}
	}
	if err := httpFailure(r); err != nil {
		return nil, err
	}
	if code == "" {
		return nil, &HTTPError{Status: r.Status, Text: r.Text}
	}
	// result 는 스칼라일 수 있다 (status 는 문자열, lifecycle 은 boolean). 빈 객체로 접지 않는다.
	return m["result"], nil
}

// 엣지 아이디와 이름의 문자열 공간이 겹치지 않는다 — 이름은 영문자로 시작하는 3~35자라
// 숫자만으로 이뤄질 수 없다. 덕분에 플래그 없이 인자 하나로 둘 다 받는다.
var digitsPattern = regexp.MustCompile(`^\d+$`)

func LooksLikeEdgeID(s string) bool { return digitsPattern.MatchString(s) }

// 퍼지 대상 하나의 형식을 문서의 규칙으로 판별한다 (purge-request §요청 바디):
//
//	DIRECTORY  '/' 로 시작해 '/*' 로 끝난다        /src/images/*
//	PATTERN    '/' 로 시작해 '*.확장자' 로 끝난다   /static/*.png
//	URL        와일드카드가 없다                   /src/css/main.css?version=2024
var patternSuffix = regexp.MustCompile(`\*\.[A-Za-z0-9]+$`)

func ClassifyTarget(t string) (string, error) {
	if !strings.HasPrefix(t, "/") {
		return "", fmt.Errorf("퍼지 대상은 '/' 로 시작해야 한다: '%s'", t)
	}
	if patternSuffix.MatchString(t) {
		return "PATTERN", nil
	}
	if strings.HasSuffix(t, "/*") {
		return "DIRECTORY", nil
	}
	if strings.Contains(t, "*") {
		return "", fmt.Errorf("URL 단위 퍼지에는 와일드카드를 쓸 수 없다: '%s'", t)
	}
	return "URL", nil
}

// InferPurgeType — API 는 요청당 purgeType 을 하나만 받는다. 섞인 목록을 조용히 한 종류로
// 몰면 의도하지 않은 범위가 지워지므로 거부한다.
func InferPurgeType(targets []string) (string, error) {
	if len(targets) == 0 {
		return "ALL", nil
	}
	var kinds []string
	for _, t := range targets {
		k, err := ClassifyTarget(t)
		if err != nil {
			return "", err
		}
		if !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) > 1 {
		return "", fmt.Errorf("퍼지 유형이 섞였다 (%s) — 한 번에 한 유형만 요청할 것", strings.Join(kinds, ", "))
	}
	return kinds[0], nil
}

func (s *Edge) Profiles(ctx context.Context) ([]map[string]any, error) {
	v, err := s.call(ctx, "GET", "/api/v1/profiles", nil)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

func (s *Edge) profileEdges(ctx context.Context, profileID string) ([]map[string]any, error) {
	v, err := s.call(ctx, "GET", "/api/v1/profiles/"+encodeURIComponent(profileID)+"/cdn-edges", nil)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

// AllEdges — 프로필을 생략하면 전부 훑는다. 엣지 목록 API 가 프로필 하위라 이름으로 엣지를
// 찾으려면 어차피 순회가 필요하고, 프로필이 하나뿐인 계정에서 id 를 외우게 할 이유가 없다.
func (s *Edge) AllEdges(ctx context.Context, profileRef string) ([]map[string]any, error) {
	profiles, err := s.Profiles(ctx)
	if err != nil {
		return nil, err
	}

	targets := profiles
	if profileRef != "" {
		targets = nil
		for _, p := range profiles {
			if Str(p, "id") == profileRef || Str(p, "profileName") == profileRef {
				targets = append(targets, p)
			}
		}
		if len(targets) == 0 {
			return nil, fmt.Errorf("profile '%s' 없음 — 'ncp edge profiles' 로 확인", profileRef)
		}
	}

	out := []map[string]any{}
	for _, p := range targets {
		list, err := s.profileEdges(ctx, Str(p, "id"))
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			merged := make(map[string]any, len(e)+1)
			for k, v := range e {
				merged[k] = v
			}
			merged["profileName"] = p["profileName"]
			out = append(out, merged)
		}
	}
	return out, nil
}

func PickEdgeID(edges []map[string]any, ref string) (string, error) {
	m, err := PickOne(ref, edges, RefSpec{
		Kind: "edge", Hint: "'ncp edge list' 로 확인",
		NameKey: "edgeName", IDKey: "id", IDLabel: "edgeId",
		Detail: func(e map[string]any) string {
			return fmt.Sprintf("(profile %s, %s)", Str(e, "profileName"), Str(e, "statusType"))
		},
	})
	if err != nil {
		return "", err
	}
	return Str(m, "id"), nil
}

func (s *Edge) ResolveID(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", errors.New("edge name 또는 edgeId 가 필요하다")
	}
	if LooksLikeEdgeID(ref) {
		return ref, nil
	}
	edges, err := s.AllEdges(ctx, "")
	if err != nil {
		return "", err
	}
	return PickEdgeID(edges, ref)
}

// 문서(edge-information)는 상세 조회를 `/api/v1/cdn-edge/{edgeId}` 단수형으로 적어 두었지만
// 실제로는 404 이고 복수형이 200 이다. 필드 표와 curl 예시가 둘 다 단수형이라 오타로 보이지
// 않는데도 그렇다 — 실호출로 확인한 사실이다. 문서를 그대로 옮기면 여기서 막힌다.
func edgePath(id, suffix string) string {
	return "/api/v1/cdn-edges/" + encodeURIComponent(id) + suffix
}

func (s *Edge) Get(ctx context.Context, id string) (map[string]any, error) {
	v, err := s.call(ctx, "GET", edgePath(id, ""), nil)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("엣지 상세 응답이 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

func (s *Edge) Status(ctx context.Context, id string) (any, error) {
	return s.call(ctx, "GET", edgePath(id, "/status"), nil)
}

// WithoutTokenKey — 상세 조회 응답은 edgeAuth.tokenKey 를 평문으로 준다. 서명 URL 을 위조할
// 수 있는 키다. 사람용 출력은 켜짐 여부와 토큰 이름만 보여주므로, --json 이 응답 원문을
// 그대로 흘리면 그 억제가 무의미해진다. 페이로드는 이 함수를 통과한 것만 쓴다.
func WithoutTokenKey(d map[string]any) map[string]any {
	auth := Obj(d, "cachingConfig", "edgeAuth")
	if auth == nil {
		return d
	}
	if tk, _ := auth["tokenKey"].(string); tk == "" {
		return d
	}

	safeAuth := make(map[string]any, len(auth))
	for k, v := range auth {
		if k != "tokenKey" {
			safeAuth[k] = v
		}
	}
	// 키만 빠지고 나머지 설정은 남아야 한다 — 통째로 지우면 --json 이 쓸모를 잃는다.
	safeCaching := make(map[string]any, len(Obj(d, "cachingConfig")))
	for k, v := range Obj(d, "cachingConfig") {
		safeCaching[k] = v
	}
	safeCaching["edgeAuth"] = safeAuth

	safe := make(map[string]any, len(d))
	for k, v := range d {
		safe[k] = v
	}
	safe["cachingConfig"] = safeCaching
	return safe
}

// 인증서 목록과 상세의 연결 엣지는 `{ content, pageable }` 로 페이징한다. pageNo 는 1-base 이고
// 0 도 첫 페이지를 준다. offset(페이지 크기)은 50 을 넘기면 에러 없이 50 으로 깎인다 — 실호출 확인.
const edgeCertPageSize = 50

func edgePages(page func(n int) (map[string]any, error)) ([]map[string]any, error) {
	out := []map[string]any{}
	for n := 1; ; n++ {
		p, err := page(n)
		if err != nil {
			return nil, err
		}
		batch := Objs(p, "content")
		out = append(out, batch...)
		if len(batch) == 0 || len(out) >= int(Num(p, "pageable", "totalCount")) {
			return out, nil
		}
	}
}

func certPageQuery(n int) string {
	return "?pageNo=" + strconv.Itoa(n) + "&offset=" + strconv.Itoa(edgeCertPageSize)
}

func (s *Edge) Certificates(ctx context.Context) ([]map[string]any, error) {
	return edgePages(func(n int) (map[string]any, error) {
		v, err := s.call(ctx, "GET", "/api/v1/certificate/provisioning"+certPageQuery(n), nil)
		if err != nil {
			return nil, err
		}
		d, _ := v.(map[string]any)
		return d, nil
	})
}

// Certificate 는 상세를 주되 연결 엣지(linkedEdges.content)를 전 페이지 합쳐 넣는다.
// 응답에 개인키·비밀 필드는 없다 — 일련 번호·도메인·만료일뿐이다(실호출 확인).
func (s *Edge) Certificate(ctx context.Context, slotID string) (map[string]any, error) {
	var first map[string]any
	linked, err := edgePages(func(n int) (map[string]any, error) {
		v, err := s.call(ctx, "GET", "/api/v1/certificate/provisioning/"+encodeURIComponent(slotID)+certPageQuery(n), nil)
		if err != nil {
			return nil, err
		}
		d, _ := v.(map[string]any)
		if first == nil {
			first = d
		}
		return Obj(d, "linkedEdges"), nil
	})
	if err != nil {
		return nil, err
	}
	if first == nil {
		return nil, fmt.Errorf("인증서 상세 응답이 객체가 아니다")
	}
	edges := maps.Clone(Obj(first, "linkedEdges"))
	if edges == nil {
		edges = map[string]any{}
	}
	edges["content"] = linked
	out := maps.Clone(first)
	out["linkedEdges"] = edges
	return out, nil
}

func (s *Edge) Purge(ctx context.Context, edgeID int64, purgeType string, targets []string) ([]any, error) {
	body := purgeBody{EdgeID: edgeID, PurgeType: purgeType}
	// ALL 은 purgeTarget 필드 자체를 생략한다 (purge-request §요청 바디).
	if purgeType != "ALL" {
		body.PurgeTarget = targets
	}
	v, err := s.call(ctx, "POST", "/api/v1/purge", body)
	if err != nil {
		return nil, err
	}
	a, _ := v.([]any)
	return a, nil
}

func (s *Edge) PurgeStatus(ctx context.Context, purgeRequestID string) (map[string]any, error) {
	v, err := s.call(ctx, "GET", "/api/v1/purge/"+encodeURIComponent(purgeRequestID), nil)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("퍼지 상태 응답이 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

// EdgeBulkOp — start / stop / rm 은 전부 "엣지 아이디 배열을 바디로 받아 boolean 을 준다"
// 형태다. 삭제만 경로에 동사가 없고 메서드로 구분한다.
type EdgeBulkOp struct {
	method string
	path   string
}

var (
	EdgeStart  = EdgeBulkOp{"POST", "/api/v1/cdn-edges/activate"}
	EdgeStop   = EdgeBulkOp{"POST", "/api/v1/cdn-edges/stop"}
	EdgeDelete = EdgeBulkOp{"DELETE", "/api/v1/cdn-edges"}
)

func (s *Edge) Bulk(ctx context.Context, op EdgeBulkOp, ids []int64) (any, error) {
	return s.call(ctx, op.method, op.path, edgeBulkBody{Edges: ids})
}

type purgeBody struct {
	EdgeID      int64    `json:"edgeId"`
	PurgeType   string   `json:"purgeType"`
	PurgeTarget []string `json:"purgeTarget,omitempty"`
}

type edgeBulkBody struct {
	Edges []int64 `json:"edges"`
}

// ResolveWithProfile — 통계 경로는 `/statistics/{profileId}/{edgeId}` 라 엣지 아이디만으로는 부를 수
// 없다. 이름이면 목록에 profileId 가 같이 오고, 아이디면 상세 조회로 얻는다.
func (s *Edge) ResolveWithProfile(ctx context.Context, ref string) (id, profileID string, err error) {
	if ref == "" {
		return "", "", errors.New("edge name 또는 edgeId 가 필요하다")
	}
	if LooksLikeEdgeID(ref) {
		d, err := s.Get(ctx, ref)
		if err != nil {
			return "", "", err
		}
		return ref, Str(d, "profileId"), nil
	}
	edges, err := s.AllEdges(ctx, "")
	if err != nil {
		return "", "", err
	}
	if id, err = PickEdgeID(edges, ref); err != nil {
		return "", "", err
	}
	for _, e := range edges {
		if Str(e, "id") == id {
			profileID = Str(e, "profileId")
			break
		}
	}
	return id, profileID, nil
}

const edgeStatsMaxAge = 730 * Day

// EdgeStatsWindow — 730일보다 오래된 dateFrom 은 에러가 아니라 조용히 잘려 빈 통계가 온다(실호출
// 확인). 왕복 전에 거부한다. dateTo 가 미래인 것은 서버가 받아들이고 현재까지만 채운다.
func EdgeStatsWindow(start, end, now time.Time) (dateFrom, dateTo string, err error) {
	if now.Sub(start) > edgeStatsMaxAge {
		return "", "", fmt.Errorf("통계는 %d일 전까지만 조회할 수 있다: %s", int(edgeStatsMaxAge/Day), ISOSeconds(start))
	}
	return ISOSeconds(start), ISOSeconds(end), nil
}

// Stats 는 기간 합계와 시계열을 담은 result 를 그대로 준다. 날짜만 있는 dateFrom 은 서버가 0040 으로
// 거부하므로 EdgeStatsWindow 를 거친 값을 넘긴다.
func (s *Edge) Stats(ctx context.Context, profileID, id, dateFrom, dateTo string) (map[string]any, error) {
	path := "/api/v1/statistics/" + encodeURIComponent(profileID) + "/" + encodeURIComponent(id) +
		"?dateFrom=" + encodeURIComponent(dateFrom) + "&dateTo=" + encodeURIComponent(dateTo)
	v, err := s.call(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("엣지 통계 응답이 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}
