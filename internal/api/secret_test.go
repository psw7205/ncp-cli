package api

import (
	"testing"
	"time"
)

// Secret Manager 엔드포인트는 KR 격리 키·일본 리전에서 host 에 path 가 붙는다.
// 그 path 를 host 쪽에 남겨두면 요청 URL 에만 반영되고 서명 입력에서 빠진다.
func TestSplitEndpoint(t *testing.T) {
	for _, tc := range []struct{ in, origin, base string }{
		{"https://secretmanager.apigw.ntruss.com", "https://secretmanager.apigw.ntruss.com", ""},
		{"https://ocapi-kr.ncloud.com/secretmanager", "https://ocapi-kr.ncloud.com", "/secretmanager"},
		// 뒤 슬래시는 basePath 에서 떨어져야 한다 — 남으면 `//api/v1/...` 이 되어 서명까지 오염된다.
		{"https://ocapi-jp.ncloud.com/secretmanager/", "https://ocapi-jp.ncloud.com", "/secretmanager"},
	} {
		origin, base, err := SplitEndpoint(tc.in)
		if err != nil || origin != tc.origin || base != tc.base {
			t.Errorf("SplitEndpoint(%q) = %q, %q, %v; want %q, %q", tc.in, origin, base, err, tc.origin, tc.base)
		}
	}
}

// url.Parse 는 스킴 없는 문자열을 relative URL 로 읽고 에러를 내지 않는다. Scheme/Host 를
// 직접 보지 않으면 이 오설정이 조용히 통과한다.
func TestSplitEndpointRejectsSchemeless(t *testing.T) {
	for _, bad := range []string{"ocapi-kr.ncloud.com/secretmanager", "/secretmanager", "", "https://"} {
		_, _, err := SplitEndpoint(bad)
		wantErr(t, err, "NCP_SECRETMANAGER_ENDPOINT 가 URL 이 아니다")
	}
}

// 이름과 ID 를 인자 하나로 받는 근거: 둘의 문자열 공간이 겹치지 않는다.
func TestLooksLikeSecretID(t *testing.T) {
	id := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" // 64 hex
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{id, true},
		{"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", true},
		{id[:63], false},
		{id + "a", false},
		{"g" + id[:63], false}, // hex 가 아닌 문자 하나로 탈락
		{"db-cred", false},     // 이름 제약(최대 15자)상 유효한 이름은 절대 여기 걸리지 않는다
		{"", false},
	} {
		if got := LooksLikeSecretID(tc.in); got != tc.want {
			t.Errorf("LooksLikeSecretID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestAssertSecretName(t *testing.T) {
	for _, good := range []string{"abc", "db-cred", "a_b-c9", "aaaaaaaaaaaaaaa"} {
		if err := AssertSecretName(good); err != nil {
			t.Errorf("%q 는 유효해야 한다: %v", good, err)
		}
	}
	for _, bad := range []string{"ab", "aaaaaaaaaaaaaaaa", "1abc", "-abc", "db.cred", "db cred", ""} {
		wantErr(t, AssertSecretName(bad), "invalid secret name")
	}
}

// 평문·배열·스칼라는 서버가 json형식 에러로 거부한다 — 왕복 전에 걸러야 한다.
func TestAssertSecretValue(t *testing.T) {
	for _, good := range []string{`{"password":"p"}`, `{}`, `{"a":{"b":1}}`} {
		if err := AssertSecretValue(good); err != nil {
			t.Errorf("%q 는 유효해야 한다: %v", good, err)
		}
	}
	for _, bad := range []string{"plain-text", `["a"]`, `"str"`, "42", "null", "", `{"a":1}x`} {
		wantErr(t, AssertSecretValue(bad), "JSON 객체만 허용")
	}
}

// rotationTargets 는 요청 바디에 그대로 실린다 — 등장 순서를 보존해야 한다.
func TestInferRotationTargets(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{`{"password":"p","user":"u"}`, []string{"password", "user"}},
		{`{"user":"u","password":"p"}`, []string{"user", "password"}},
		{`{}`, []string{}},
		{"plain-text-secret", []string{}},
		{`["a","b"]`, []string{}},
		{`"just-a-string"`, []string{}},
		{"42", []string{}},
		{"null", []string{}},
	} {
		got := InferRotationTargets(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("InferRotationTargets(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("InferRotationTargets(%q) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}

const secretID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func secretListStub(totalPageNo int, secrets ...map[string]any) stub {
	return ok(map[string]any{"code": "SUCCESS", "data": map[string]any{
		"totalPageNo": totalPageNo, "currentPageNo": 1, "secretList": secrets,
	}})
}

func secretDataStub(data map[string]any) stub {
	return ok(map[string]any{"code": "SUCCESS", "data": data})
}

var dbCred = map[string]any{
	"secretId": secretID, "secretName": "db-cred", "secretStatus": "ENABLE",
	"secretType": "BASIC", "region": "KR", "registerDate": 1753065580243,
}

// 전체 스테이지 API(`/values`)를 부르면 previous·pending 이 삭제된다 — 반드시 `/values/active`.
func TestSecretSetUsesActiveStageOnly(t *testing.T) {
	h := newHarness(t,
		secretListStub(1, dbCred),
		secretDataStub(map[string]any{"encryptedSecretValue": map[string]any{"value": "ncpkms:v1:x"}}),
	)

	svc := h.secret("/secretmanager")
	id, err := svc.ResolveID(t.Context(), "db-cred")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetActive(t.Context(), id, `{"password":"new"}`); err != nil {
		t.Fatal(err)
	}

	h.wantTails(
		"GET /secretmanager/api/v1/secrets?pageNo=1",
		"PUT /secretmanager/api/v1/secrets/"+secretID+"/values/active",
	)
	h.wantBody(1, `{"value":"{\"password\":\"new\"}"}`)
}

// HTML escape 를 켜 두면 '&' 를 담은 값이 다르게 저장된다.
func TestSecretSetDoesNotEscapeHTMLInBody(t *testing.T) {
	h := newHarness(t, secretDataStub(map[string]any{}))

	if err := h.secret("").SetActive(t.Context(), secretID, `{"u":"a&b<c>"}`); err != nil {
		t.Fatal(err)
	}
	h.wantBody(0, `{"value":"{\"u\":\"a&b<c>\"}"}`)
}

func TestSecretListPaginates(t *testing.T) {
	second := map[string]any{"secretId": "b", "secretName": "api-token"}
	h := newHarness(t, secretListStub(2, dbCred), secretListStub(2, second))

	got, err := h.secret("").List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/secrets?pageNo=1", "GET /api/v1/secrets?pageNo=2")
	if len(got) != 2 || Str(got[1], "secretName") != "api-token" {
		t.Fatalf("got %v", got)
	}
}

// 어느 시크릿을 바꿨는지 모르는 채로 쓰기가 성공하는 것이 최악의 결과다.
func TestSecretAmbiguousNameFails(t *testing.T) {
	other := map[string]any{"secretId": "bbbb", "secretName": "db-cred", "secretStatus": "DISABLE"}
	h := newHarness(t, secretListStub(1, dbCred, other))

	_, err := h.secret("").ResolveID(t.Context(), "db-cred")
	wantErr(t, err, "secret 'db-cred' 가 2개 — secretId 로 지정할 것:")
	wantErr(t, err, "\n  bbbb (DISABLE)")
}

func TestSecretResolveByIDSkipsList(t *testing.T) {
	h := newHarness(t, secretDataStub(map[string]any{"secretStatus": "DISABLE", "updateDate": 1}))

	svc := h.secret("")
	id, err := svc.ResolveID(t.Context(), secretID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Transition(t.Context(), id, "disable"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/secrets/" + secretID + "/disable")
}

func TestSecretTransitionPaths(t *testing.T) {
	for action, want := range map[string]string{
		"enable":           "/api/v1/secrets/" + secretID + "/enable",
		"disable":          "/api/v1/secrets/" + secretID + "/disable",
		"request-deletion": "/api/v1/secrets/" + secretID + "/request-deletion",
		"cancel-deletion":  "/api/v1/secrets/" + secretID + "/cancel-deletion",
	} {
		h := newHarness(t, secretDataStub(map[string]any{}))
		if _, err := h.secret("").Transition(t.Context(), secretID, action); err != nil {
			t.Fatal(err)
		}
		h.wantTails("POST " + want)
	}
}

// 조건부 필수를 피하는 최소 바디. 필드 순서까지 고정한다.
func TestSecretCreateMinimalBody(t *testing.T) {
	h := newHarness(t, secretDataStub(map[string]any{
		"secretId": secretID, "secretName": "db-cred", "secretStatus": "ENABLE",
	}))

	if _, err := h.secret("").Create(t.Context(), "db-cred", `{"password":"p","user":"u"}`, "prod db"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/secrets")
	h.wantBody(0, `{"secretName":"db-cred","secretType":"BASIC","autoRotationYN":"N",`+
		`"protectionKeyType":"DEFAULT","kmsBoundaryType":"ISOLATED",`+
		`"secretValue":{"value":"{\"password\":\"p\",\"user\":\"u\"}","rotationTargets":["password","user"]},`+
		`"memo":"prod db"}`)
}

// memo 가 없으면 필드 자체를 보내지 않는다.
func TestSecretCreateOmitsEmptyMemo(t *testing.T) {
	h := newHarness(t, secretDataStub(map[string]any{}))

	if _, err := h.secret("").Create(t.Context(), "db-cred", `{}`, ""); err != nil {
		t.Fatal(err)
	}
	h.wantBody(0, `{"secretName":"db-cred","secretType":"BASIC","autoRotationYN":"N",`+
		`"protectionKeyType":"DEFAULT","kmsBoundaryType":"ISOLATED",`+
		`"secretValue":{"value":"{}","rotationTargets":[]}}`)
}

func TestSecretMemoBody(t *testing.T) {
	h := newHarness(t, secretDataStub(map[string]any{"memo": "prod db"}))

	memo, err := h.secret("").SetMemo(t.Context(), secretID, "prod db")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("PUT /api/v1/secrets/" + secretID + "/memo")
	h.wantBody(0, `{"memo":"prod db"}`)
	if memo != "prod db" {
		t.Errorf("memo = %q", memo)
	}
}

func TestSecretRejectsErrorInBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"error": map[string]any{"errorCode": "FORBIDDEN", "message": "Forbidden", "details": "no permission"},
	}))

	_, err := h.secret("").List(t.Context())
	wantErr(t, err, "API error — FORBIDDEN / Forbidden / no permission")
}

// ms 타임스탬프가 float64 를 거치면 1.753065580243e+12 가 된다.
func TestSecretPreservesLargeIntegers(t *testing.T) {
	h := newHarness(t, secretListStub(1, dbCred))

	got, err := h.secret("").List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s := Str(got[0], "registerDate"); s != "1753065580243" {
		t.Fatalf("registerDate = %q", s)
	}
}

// ── 로그·트리거·보호 키·자동 교체 ────────────────────────────────────────────

// 로그는 문서상 목록 API 와 페이지 필드 이름이 다르다(result / totalPage). 시각 단위(ms)가
// 틀려도 왕복은 성공할 수 있어 쿼리 문자열을 축자로 고정한다.
func TestSecretLogsQueryAndPaging(t *testing.T) {
	full := make([]any, secretLogPageSize)
	for i := range full {
		full[i] = map[string]any{"timestamp": "2026-10-06T00:00:00Z"}
	}
	h := newHarness(t,
		secretDataStub(map[string]any{"currentPage": 1, "totalPage": 2, "result": full}),
		secretDataStub(map[string]any{"currentPage": 2, "totalPage": 2, "result": []any{map[string]any{"timestamp": "x",
			"message": `{"action":"RETRY_ROTATION","jobToken":"job-token-1"}`}}}),
	)
	from := time.UnixMilli(1759708800000)
	to := time.UnixMilli(1759795200123)

	got, err := h.secret("/secretmanager").Logs(t.Context(), secretID, from, to)
	if err != nil {
		t.Fatal(err)
	}
	q := "&pageSize=100&timestampFrom=1759708800000&timestampTo=1759795200123"
	h.wantTails(
		"GET /secretmanager/api/v1/secrets/"+secretID+"/logs?pageNo=1"+q,
		"GET /secretmanager/api/v1/secrets/"+secretID+"/logs?pageNo=2"+q,
	)
	if len(got) != secretLogPageSize+1 {
		t.Fatalf("로그 %d건", len(got))
	}
	if _, ok := got[secretLogPageSize]["message"]; ok {
		t.Error("jobToken 을 담은 message 가 남았다")
	}
}

func TestSecretTriggersAndKeysPaths(t *testing.T) {
	h := newHarness(t,
		secretDataStub(map[string]any{"triggerList": []any{map[string]any{"id": "t1", "name": "rotator"}}}),
		secretDataStub(map[string]any{"keyList": []any{map[string]any{"keyId": 0, "keyName": "default"}}}),
	)
	svc := h.secret("")
	triggers, err := svc.Triggers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	keys, err := svc.ProtectionKeys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/triggers", "GET /api/v1/keys")
	if len(triggers) != 1 || len(keys) != 1 || Str(keys[0], "keyId") != "0" {
		t.Fatalf("triggers %v keys %v", triggers, keys)
	}
}

func TestSecretResolveTriggerID(t *testing.T) {
	list := secretDataStub(map[string]any{"triggerList": []any{
		map[string]any{"id": "t1", "name": "rotator"},
		map[string]any{"id": "t2", "name": "dup"},
		map[string]any{"id": "t3", "name": "dup"},
	}})
	for ref, want := range map[string]string{"t1": "t1", "rotator": "t1"} {
		got, err := newHarness(t, list).secret("").ResolveTriggerID(t.Context(), ref)
		if err != nil || got != want {
			t.Errorf("%s → %q, %v; want %q", ref, got, err, want)
		}
	}
	_, err := newHarness(t, list).secret("").ResolveTriggerID(t.Context(), "dup")
	wantErr(t, err, "trigger 'dup' 가 2개")
	_, err = newHarness(t, list).secret("").ResolveTriggerID(t.Context(), "nope")
	wantErr(t, err, "'ncp secret triggers' 로 확인")
}

func TestAssertRotationPeriod(t *testing.T) {
	for _, good := range []int{1, 90, 730} {
		if err := AssertRotationPeriod(good); err != nil {
			t.Errorf("%d: %v", good, err)
		}
	}
	for _, bad := range []int{0, -1, 731} {
		wantErr(t, AssertRotationPeriod(bad), "1~730일")
	}
}

// 주기·트리거를 주지 않으면 필드를 생략해 서버 기본값(90일·연결된 트리거)을 쓴다.
func TestSecretEnableAutoRotationBody(t *testing.T) {
	h := newHarness(t, secretDataStub(map[string]any{}), secretDataStub(map[string]any{}))
	svc := h.secret("")
	if _, err := svc.EnableAutoRotation(t.Context(), secretID, 30, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EnableAutoRotation(t.Context(), secretID, 0, ""); err != nil {
		t.Fatal(err)
	}
	p := "POST /api/v1/secrets/" + secretID + "/enable-auto-rotation"
	h.wantTails(p, p)
	h.wantBody(0, `{"rotationPeriod":30,"triggerId":"t1"}`)
	h.wantBody(1, `{}`)
}

// slug 는 cancel-rotation-job 이지만 URI 는 /cancel-rotation 이다. 성공 응답의 data 는 null 이다.
func TestSecretDisableAndCancelRotationPaths(t *testing.T) {
	h := newHarness(t,
		secretDataStub(map[string]any{"secretId": secretID, "autoRotationYN": "N"}),
		ok(map[string]any{"code": "SUCCESS", "data": nil}),
	)
	svc := h.secret("")
	if _, err := svc.DisableAutoRotation(t.Context(), secretID); err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelRotation(t.Context(), secretID); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"POST /api/v1/secrets/"+secretID+"/disable-auto-rotation",
		"POST /api/v1/secrets/"+secretID+"/cancel-rotation",
	)
	h.wantBody(0, "")
	h.wantBody(1, "")
}
