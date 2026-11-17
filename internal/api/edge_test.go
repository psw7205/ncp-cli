package api

import (
	"testing"
	"time"
)

// Akamai 공식 구현(akamai/EdgeAuth-Token-Python 의 cms_edgeauth.py)을 실제로 실행해 받은
// 출력이다. 엣지 인증 토큰이 틀리면 전량 403 이고 서명 오류와 구분되지 않으므로, 규격 이탈을
// 여기서 잡는다.
//
// NCP 가이드에도 예시 토큰이 있지만 값이 다르다. 가이드가 지목한 그 SDK 에 가이드가 적은
// 키·시각·ACL 을 그대로 넣어도 재현되지 않는다 — 기준은 SDK 이지 가이드의 예시가 아니다.
func TestSignTokenGoldenVectors(t *testing.T) {
	got, err := SignToken("b2b1", 1592208387, []string{"/sample.pdf*"}, 1592204787)
	want := "st=1592204787~exp=1592208387~acl=/sample.pdf*~hmac=" +
		"5b973b1ac017ec672de1848e1dc62eaa33835f1902b985e2e36d7d41b7c15a3c"
	if err != nil || got != want {
		t.Errorf("st 포함:\n  got  %q\n  want %q\n  err %v", got, want, err)
	}

	// st 를 생략하면 해시 입력에서도 통째로 빠진다 — 빈 필드를 남기는 게 아니다
	got, err = SignToken("b2b1", 1592208387, []string{"/sample.pdf*"}, 0)
	want = "exp=1592208387~acl=/sample.pdf*~hmac=" +
		"9f7793cf83f4b04df6e61e5f4f7bd7921f092f635a3deb6306d2249b8a52dd12"
	if err != nil || got != want {
		t.Errorf("st 생략:\n  got  %q\n  want %q\n  err %v", got, want, err)
	}

	// ACL 이 여러 개면 '!' 로 잇는다 (필드 구분자 '~' 와 다르다)
	got, err = SignToken("deadbeef", 1700000000, []string{"/a/*", "/b/*"}, 0)
	want = "exp=1700000000~acl=/a/*!/b/*~hmac=" +
		"56fbb419a906db9a3cc6a090a98c442e575cdf9e69117537f40de93cb7e99508"
	if err != nil || got != want {
		t.Errorf("ACL 복수:\n  got  %q\n  want %q\n  err %v", got, want, err)
	}
}

// hex 디코딩이 잘못된 키를 조용히 자르면 그럴듯한 토큰이 만들어지고 엣지에서만 403 으로 드러난다.
func TestAssertTokenKey(t *testing.T) {
	for _, bad := range []string{"abc", "zz", "b2b1x", "", "g0", "b2 b1"} {
		wantErr(t, AssertTokenKey(bad), "짝수 길이 hex")
	}
	for _, good := range []string{"b2b1", "B2B1", "deadbeef"} {
		if err := AssertTokenKey(good); err != nil {
			t.Errorf("%q 는 유효해야 한다: %v", good, err)
		}
	}
}

func TestSignTokenRequiresACL(t *testing.T) {
	_, err := SignToken("b2b1", 1, nil, 0)
	wantErr(t, err, "acl 이 필요하다")
}

func TestLooksLikeEdgeID(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"1001", true}, {"0", true},
		// 이름은 영문자로 시작하는 3~35자라 숫자만으로 이뤄질 수 없다
		{"cdn", false}, {"edge-1", false}, {"1001a", false}, {"", false},
	} {
		if got := LooksLikeEdgeID(tc.in); got != tc.want {
			t.Errorf("LooksLikeEdgeID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestClassifyTarget(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"/src/images/*", "DIRECTORY"},
		{"/static/*.png", "PATTERN"},
		{"/static/images/*.css", "PATTERN"},
		{"/src/css/main.css?version=2024", "URL"},
		{"/", "URL"},
	} {
		got, err := ClassifyTarget(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ClassifyTarget(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	_, err := ClassifyTarget("src/images/*")
	wantErr(t, err, "'/' 로 시작해야")
	// URL 단위에는 와일드카드를 쓸 수 없다 — DIRECTORY/PATTERN 어느 형식도 아닌 별표는 거부한다
	_, err = ClassifyTarget("/src/*/thumb.png")
	wantErr(t, err, "와일드카드")
}

func TestInferPurgeType(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want string
	}{
		{nil, "ALL"},
		{[]string{"/a/*", "/b/*"}, "DIRECTORY"},
		{[]string{"/a/x.css"}, "URL"},
	} {
		got, err := InferPurgeType(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("InferPurgeType(%v) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	// API 는 요청당 유형 하나만 받는다. 섞인 목록을 한 종류로 몰면 의도 밖 범위가 지워진다.
	_, err := InferPurgeType([]string{"/a/*", "/b/main.css"})
	wantErr(t, err, "퍼지 유형이 섞였다 (DIRECTORY, URL)")
}

func edgeEnvelope(result any) stub {
	return ok(map[string]any{"code": "0000", "message": "Success", "result": result})
}

var (
	testProfiles = edgeEnvelope([]any{map[string]any{"id": 501, "customerId": 42, "profileName": "prof"}})
	testEdge     = map[string]any{
		"id": 1001, "profileId": 501, "edgeName": "cdn", "statusType": "RUNNING",
		"serviceRegionType": "KOREA", "originalCopyDomain": "bucket.kr.object.ncloudstorage.com",
		"domainName": "cdn.example.com",
	}
)

// 회귀 방지의 핵심. 문서(edge-information)는 상세 조회를 `/api/v1/cdn-edge/{edgeId}` 단수형으로
// 적어 두었지만 실제 API 는 404 를 준다. 문서를 그대로 옮기는 "수정"이 들어오면 여기서 깨진다.
func TestEdgeGetUsesPluralPath(t *testing.T) {
	h := newHarness(t, edgeEnvelope(map[string]any{"edgeName": "cdn"}))

	if _, err := h.edge().Get(t.Context(), "1001"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/cdn-edges/1001")
}

func TestEdgeResolvesNameThroughProfiles(t *testing.T) {
	h := newHarness(t, testProfiles, edgeEnvelope([]any{testEdge}), edgeEnvelope("RUNNING"))

	svc := h.edge()
	id, err := svc.ResolveID(t.Context(), "cdn")
	if err != nil {
		t.Fatal(err)
	}
	status, err := svc.Status(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /api/v1/profiles",
		"GET /api/v1/profiles/501/cdn-edges",
		"GET /api/v1/cdn-edges/1001/status",
	)
	// result 가 스칼라 문자열이다 — 객체로 접으면 여기서 깨진다
	if AsStr(status) != "RUNNING" {
		t.Fatalf("status = %#v", status)
	}
}

func TestEdgeResolveByIDSkipsList(t *testing.T) {
	h := newHarness(t, edgeEnvelope("STOPPED"))

	svc := h.edge()
	id, err := svc.ResolveID(t.Context(), "1001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Status(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/cdn-edges/1001/status")
}

// 어느 엣지를 퍼지했는지 모르는 채로 성공하는 것이 최악의 결과다.
func TestEdgeAmbiguousNameFails(t *testing.T) {
	h := newHarness(t,
		edgeEnvelope([]any{
			map[string]any{"id": 1, "profileName": "a", "profileId": 1},
			map[string]any{"id": 2, "profileName": "b", "profileId": 2},
		}),
		edgeEnvelope([]any{testEdge}),
		edgeEnvelope([]any{map[string]any{"id": 99, "edgeName": "cdn", "statusType": "RUNNING", "profileId": 2}}),
	)

	_, err := h.edge().ResolveID(t.Context(), "cdn")
	wantErr(t, err, "edge 'cdn' 가 2개 — edgeId 로 지정할 것:")
	wantErr(t, err, "\n  1001 (profile a, RUNNING)")
}

func TestEdgeListFiltersByProfileName(t *testing.T) {
	h := newHarness(t, testProfiles, edgeEnvelope([]any{testEdge}))

	edges, err := h.edge().AllEdges(t.Context(), "prof")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/profiles", "GET /api/v1/profiles/501/cdn-edges")
	if len(edges) != 1 || Str(edges[0], "profileName") != "prof" {
		t.Fatalf("got %v", edges)
	}
}

func TestEdgeListRejectsUnknownProfile(t *testing.T) {
	h := newHarness(t, testProfiles)

	_, err := h.edge().AllEdges(t.Context(), "nope")
	wantErr(t, err, "profile 'nope' 없음 — 'ncp edge profiles' 로 확인")
}

// ALL 은 purgeTarget 필드 자체를 생략한다. edgeId 는 Long 이라 문자열로 보내지 않는다.
func TestEdgePurgeAllOmitsTarget(t *testing.T) {
	h := newHarness(t, edgeEnvelope([]any{90000}))

	if _, err := h.edge().Purge(t.Context(), 1001, "ALL", nil); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/purge")
	h.wantBody(0, `{"edgeId":1001,"purgeType":"ALL"}`)
}

func TestEdgePurgeWithTargets(t *testing.T) {
	h := newHarness(t, edgeEnvelope([]any{90001}))

	ids, err := h.edge().Purge(t.Context(), 1001, "PATTERN", []string{"/static/*.png"})
	if err != nil {
		t.Fatal(err)
	}
	h.wantBody(0, `{"edgeId":1001,"purgeType":"PATTERN","purgeTarget":["/static/*.png"]}`)
	if len(ids) != 1 || AsStr(ids[0]) != "90001" {
		t.Fatalf("got %v", ids)
	}
}

// 삭제만 경로에 동사가 없고 메서드로 구분한다.
func TestEdgeBulkPathsAndBody(t *testing.T) {
	for _, tc := range []struct {
		op   EdgeBulkOp
		want string
	}{
		{EdgeStart, "POST /api/v1/cdn-edges/activate"},
		{EdgeStop, "POST /api/v1/cdn-edges/stop"},
		{EdgeDelete, "DELETE /api/v1/cdn-edges"},
	} {
		h := newHarness(t, edgeEnvelope(true))
		if _, err := h.edge().Bulk(t.Context(), tc.op, []int64{1001}); err != nil {
			t.Fatal(err)
		}
		h.wantTails(tc.want)
		h.wantBody(0, `{"edges":[1001]}`)
	}
}

func TestEdgeBulkBatchesIDs(t *testing.T) {
	h := newHarness(t, edgeEnvelope(true))

	if _, err := h.edge().Bulk(t.Context(), EdgeStop, []int64{1001, 1002}); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/cdn-edges/stop")
	h.wantBody(0, `{"edges":[1001,1002]}`)
}

// 조회 응답이 tokenKey 를 평문으로 준다. --json 은 응답 원문을 그대로 내보내는 경로라,
// 사람용 출력에서 억제한 것이 여기서 되살아날 수 있다.
func TestWithoutTokenKey(t *testing.T) {
	const dummy = "aabbccddeeff00112233445566778899"
	d := map[string]any{
		"edgeName": "cdn",
		"cachingConfig": map[string]any{
			"cacheKeyHostname": "cdn.example.com",
			"edgeAuth": map[string]any{
				"enabled": true, "type": "SIGNED_URL", "tokenName": "token", "tokenKey": dummy,
			},
		},
	}

	safe := WithoutTokenKey(d)
	auth := Obj(safe, "cachingConfig", "edgeAuth")
	if _, has := auth["tokenKey"]; has {
		t.Error("tokenKey 가 남았다")
	}
	// 키만 빠지고 나머지 설정은 남아야 한다 — 통째로 지우면 --json 이 쓸모를 잃는다
	if Str(auth, "tokenName") != "token" || Str(safe, "cachingConfig", "cacheKeyHostname") != "cdn.example.com" {
		t.Errorf("다른 설정이 사라졌다: %v", safe)
	}
	// 원본은 건드리지 않는다 — 사람용 렌더러가 tokenKey 유무로 분기한다
	if Str(d, "cachingConfig", "edgeAuth", "tokenKey") != dummy {
		t.Error("원본이 변형됐다")
	}
}

// 실패 응답은 code/message/result 가 통째로 없고 error 만 온다 — 실호출로 확인한 형태다.
func TestEdgeRejectsErrorEnvelope(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"error": map[string]any{"errorCode": "300", "message": "Not Found Exception", "details": "URL not found."},
	}))

	_, err := h.edge().Profiles(t.Context())
	wantErr(t, err, "API error — 300 / Not Found Exception / URL not found.")
}

// 인증 실패의 code 는 '200' 이다. 이 값을 HTTP 상태코드처럼 읽으면 실패가 성공으로 통과한다.
func TestEdgeRejectsNonZeroCode(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"code": "200", "message": "Authentication Failed"}))

	_, err := h.edge().Profiles(t.Context())
	wantErr(t, err, "API error — 200 Authentication Failed")
}

func TestEdgeResolveRequiresRef(t *testing.T) {
	h := newHarness(t)
	_, err := h.edge().ResolveID(t.Context(), "")
	wantErr(t, err, "edge name 또는 edgeId 가 필요하다")
	if len(h.calls) != 0 {
		t.Errorf("요청 전에 거부해야 한다: %v", h.tails())
	}
}

// ── 통계 ────────────────────────────────────────────────────────────────────

func TestEdgeStatsWindow(t *testing.T) {
	now := time.Date(2026, 10, 7, 8, 0, 0, 123e6, time.UTC)

	from, to, err := EdgeStatsWindow(now.Add(-24*time.Hour), now, now)
	if err != nil || from != "2026-10-06T08:00:00Z" || to != "2026-10-07T08:00:00Z" {
		t.Errorf("24h: %s .. %s, %v", from, to, err)
	}
	// 730일보다 오래된 dateFrom 은 서버가 에러 없이 잘라 빈 통계를 준다
	_, _, err = EdgeStatsWindow(now.Add(-731*Day), now, now)
	wantErr(t, err, "730일")
	if _, _, err := EdgeStatsWindow(now.Add(-730*Day), now, now); err != nil {
		t.Errorf("730d 는 통과해야 한다: %v", err)
	}
}

var testStats = map[string]any{"dateFrom": "2026-10-06T00:00:00Z", "interval": 300}

func TestEdgeStatsByNameUsesListedProfileID(t *testing.T) {
	h := newHarness(t, testProfiles, edgeEnvelope([]any{testEdge}), edgeEnvelope(testStats))

	svc := h.edge()
	id, profileID, err := svc.ResolveWithProfile(t.Context(), "cdn")
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Stats(t.Context(), profileID, id, "2026-10-06T00:00:00Z", "2026-10-07T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /api/v1/profiles",
		"GET /api/v1/profiles/501/cdn-edges",
		"GET /api/v1/statistics/501/1001?dateFrom=2026-10-06T00%3A00%3A00Z&dateTo=2026-10-07T00%3A00%3A00Z",
	)
	if Str(got, "interval") != "300" {
		t.Fatalf("got %v", got)
	}
}

func TestEdgeStatsByIDReadsProfileFromDetail(t *testing.T) {
	h := newHarness(t, edgeEnvelope(map[string]any{"edgeName": "cdn", "profileId": 501}), edgeEnvelope(testStats))

	svc := h.edge()
	id, profileID, err := svc.ResolveWithProfile(t.Context(), "1001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Stats(t.Context(), profileID, id, "a", "b"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/cdn-edges/1001", "GET /api/v1/statistics/501/1001?dateFrom=a&dateTo=b")
}

// ── 인증서 ──────────────────────────────────────────────────────────────────

func certPage(totalCount int, content ...any) stub {
	if content == nil {
		content = []any{}
	}
	return edgeEnvelope(map[string]any{
		"content":  content,
		"pageable": map[string]any{"pageNo": 1, "offset": 50, "totalCount": totalCount},
	})
}

// offset 은 50 을 넘기면 서버가 조용히 50 으로 깎는다. 누적이 totalCount 에 닿을 때까지 넘긴다.
func TestEdgeCertificatesPaginates(t *testing.T) {
	h := newHarness(t,
		certPage(2, map[string]any{"slotId": 1}),
		certPage(2, map[string]any{"slotId": 2}),
	)
	got, err := h.edge().Certificates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /api/v1/certificate/provisioning?pageNo=1&offset=50",
		"GET /api/v1/certificate/provisioning?pageNo=2&offset=50",
	)
	if len(got) != 2 || Str(got[1], "slotId") != "2" {
		t.Fatalf("got %v", got)
	}
}

// totalCount 를 믿고 도는 루프의 안전벨트 — 빈 페이지면 멈춘다.
func TestEdgeCertificatesStopsOnEmptyPage(t *testing.T) {
	h := newHarness(t, certPage(5, map[string]any{"slotId": 1}), certPage(5))
	got, err := h.edge().Certificates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(h.calls) != 2 || len(got) != 1 {
		t.Fatalf("요청 %d개, 인증서 %d개", len(h.calls), len(got))
	}
}

// 연결 엣지는 상세 응답 안에서 페이징한다. 페이지를 합쳐 linkedEdges.content 하나로 준다.
func TestEdgeCertificateMergesLinkedEdgePages(t *testing.T) {
	detail := func(edge string) stub {
		return edgeEnvelope(map[string]any{
			"slotId":       7,
			"certificates": []any{map[string]any{"commonName": "cdn.example.com"}},
			"linkedEdges": map[string]any{
				"content":  []any{map[string]any{"edgeName": edge}},
				"pageable": map[string]any{"pageNo": 1, "offset": 50, "totalCount": 2},
			},
		})
	}
	h := newHarness(t, detail("a"), detail("b"))

	got, err := h.edge().Certificate(t.Context(), "7")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /api/v1/certificate/provisioning/7?pageNo=1&offset=50",
		"GET /api/v1/certificate/provisioning/7?pageNo=2&offset=50",
	)
	edges := Objs(got, "linkedEdges", "content")
	if len(edges) != 2 || Str(edges[1], "edgeName") != "b" {
		t.Fatalf("linkedEdges = %v", Obj(got, "linkedEdges"))
	}
	if Str(got, "certificates") == "" || Str(got, "linkedEdges", "pageable", "totalCount") != "2" {
		t.Errorf("다른 필드가 사라졌다: %v", got)
	}
}

// 서비스 고유 실패가 4xx 로 온다(없는 슬롯은 403 + code 0032 — 실호출 확인). HTTP 검사를 먼저 하면
// 'HTTP 403 — <원문>' 으로 뭉개진다.
func TestEdgeRejects4xxWithServiceCode(t *testing.T) {
	h := newHarness(t, rawStub(403, `{"code":"0032","message":"not found","status":403}`))

	_, err := h.edge().Certificate(t.Context(), "9")
	wantErr(t, err, "API error — 0032 not found")
}
