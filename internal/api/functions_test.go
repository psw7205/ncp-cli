package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// 리전이 host prefix 다. 미지원 리전을 규칙으로 조립하면 DNS 실패가 되어 원인이 안 보인다.
func TestFunctionsHostByRegion(t *testing.T) {
	c, _ := NewClient(publicSite, "a", "b")
	for region, want := range map[string]string{
		"KR":  "https://cloudfunctions.apigw.ntruss.com",
		"SGN": "https://sg-cloudfunctions.apigw.ntruss.com",
		"JPN": "https://jp-cloudfunctions.apigw.ntruss.com",
	} {
		fn, err := NewFunctions(c, region)
		if err != nil || fn.host != want {
			t.Errorf("NewFunctions(%q) host = %v, %v; want %q", region, fn, err, want)
		}
	}
	_, err := NewFunctions(c, "USWN")
	wantErr(t, err, "Cloud Functions 미지원 리전 'USWN' — 지원: KR, SGN, JPN")
}

// 패키지 없는 액션은 URI 에서 패키지 이름 '-' 다. 사용자는 이름만 쓰고, '-' 는 직접 받지 않는다.
func TestParseActionRef(t *testing.T) {
	for in, want := range map[string]ActionRef{
		"handler":     {Package: "-", Name: "handler"},
		"pkg/handler": {Package: "pkg", Name: "handler"},
	} {
		got, err := ParseActionRef(in)
		if err != nil || got != want {
			t.Errorf("ParseActionRef(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/handler", "pkg/", "pkg/a/b"} {
		_, err := ParseActionRef(in)
		wantErr(t, err, "action 은 'action' 또는 'package/action' 이다")
	}
}

// 공공 Cloud Functions 는 Classic 전용이라 VPC 계정은 422 "Please try again later." 를 받는다(실호출).
// 재시도로 풀리지 않으므로 원인을 붙인다. 민간은 같은 응답을 그대로 둔다.
func TestFunctionsInvalidPlatformNamesCause(t *testing.T) {
	const body = `{"error":{"details":"invalid platform type","errorCode":"80031","message":"Please try again later."}}`
	for _, tc := range []struct {
		site Site
		want string
	}{
		{govSite, "invalid platform type — 공공 Cloud Functions 는 Classic 플랫폼 전용이다"},
		{publicSite, "API error — 80031 / Please try again later. / invalid platform type"},
	} {
		h := newHarness(t, rawStub(422, body))
		h.c.site = tc.site.p
		_, err := h.functions().Packages(t.Context())
		wantErr(t, err, tc.want)
		if tc.site == publicSite && strings.Contains(err.Error(), "Classic") {
			t.Errorf("민간에 공공 안내가 붙었다: %v", err)
		}
	}
}

// 문서의 응답 표는 content.action 이라 적었지만 실제 키는 예시와 같은 content.actions 다(실호출 확인).
func TestFunctionsActionsUnwrapsContentActions(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"content": map[string]any{
		"actions": []any{map[string]any{"name": "handler", "type": "basic", "runtime": "nodejs:22"}},
	}}))

	got, err := h.functions().Actions(t.Context(), "-")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /ncf/api/v2/packages/-/actions?platform=vpc")
	if len(got) != 1 || Str(got[0], "name") != "handler" {
		t.Fatalf("got %v", got)
	}
}

// 목록 API 가 패키지 단위라 전체 조회는 '-' 와 패키지마다 부르고 소속을 붙인다.
func TestFunctionsAllActionsTagsPackage(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"content": []any{map[string]any{"name": "tools"}}}),
		ok(map[string]any{"content": map[string]any{"actions": []any{map[string]any{"name": "a"}}}}),
		ok(map[string]any{"content": map[string]any{"actions": []any{map[string]any{"name": "b"}}}}),
	)

	got, err := h.functions().AllActions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /ncf/api/v2/packages?platform=vpc",
		"GET /ncf/api/v2/packages/-/actions?platform=vpc",
		"GET /ncf/api/v2/packages/tools/actions?platform=vpc",
	)
	if len(got) != 2 || Str(got[0], "package") != "-" || Str(got[1], "package") != "tools" {
		t.Fatalf("got %v", got)
	}
}

// 기본 파라미터는 배포 도구가 시크릿을 넣는 자리다. --json 은 이 결과를 그대로 내보내므로
// 값·코드·토큰이 직렬화 결과 어디에도 남으면 안 된다.
func TestFunctionsDetailDropsSecrets(t *testing.T) {
	const secret = "s3cr3t-value"
	h := newHarness(t,
		ok(map[string]any{"content": map[string]any{
			"name":       "handler",
			"parameters": map[string]any{"DB_PASSWORD": secret, "API_URL": "https://x"},
			"exec":       map[string]any{"kind": "nodejs:22", "code": secret, "main": "main"},
		}}),
		ok(map[string]any{"content": map[string]any{
			"name": "gh", "type": "github",
			"execOption": []any{
				map[string]any{"key": "credential", "value": map[string]any{"username": "u", "accessToken": secret}},
				map[string]any{"key": "parameters", "value": map[string]any{"TOKEN": secret}},
				map[string]any{"key": "nested", "value": map[string]any{"parameters": map[string]any{"TOKEN": secret}}},
			},
		}}),
	)

	action, err := h.functions().Action(t.Context(), ActionRef{Package: "-", Name: "handler"})
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := h.functions().Trigger(t.Context(), "gh")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []map[string]any{action, trigger} {
		b, _ := json.Marshal(d)
		if strings.Contains(string(b), secret) {
			t.Errorf("비밀이 남았다: %s", b)
		}
	}
	if got := StrList(action, "parameterKeys"); strings.Join(got, ",") != "API_URL,DB_PASSWORD" {
		t.Errorf("parameterKeys = %v", got)
	}
	if Str(action, "exec", "kind") != "nodejs:22" || Str(trigger, "execOption") == "" {
		t.Errorf("비밀 아닌 필드까지 지웠다: %v / %v", action, trigger)
	}
}

// 실행 API 는 액션이 끝날 때까지 응답을 붙잡는다. 서버 대기 시간을 Client 타임아웃(30초)보다
// 짧게 보내야 오래 걸리는 액션도 activationId 를 돌려받는다.
func TestFunctionsInvokeWaitAndBody(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"content": map[string]any{"activationId": "a1"}}),
		ok(map[string]any{"content": map[string]any{"activationId": "a2"}}),
	)
	fn := h.functions()

	if _, err := fn.Invoke(t.Context(), ActionRef{Package: "tools", Name: "run"}, json.RawMessage(`{"name":"a&b"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := fn.Invoke(t.Context(), ActionRef{Package: "-", Name: "run"}, nil); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"POST /ncf/api/v2/packages/tools/actions/run?platform=vpc&timeout=25000",
		"POST /ncf/api/v2/packages/-/actions/run?platform=vpc&timeout=25000",
	)
	h.wantBody(0, `{"name":"a&b"}`)
	h.wantBody(1, `{}`)
}

// 실행 이력은 cron 하나로도 한 달에 수만 건이다. 전량을 돌지 않고 최신 한 페이지만 본다.
func TestFunctionsActivationsFirstPageOnly(t *testing.T) {
	page := ok(map[string]any{"content": map[string]any{"activations": []any{}, "totalCount": 5219}})
	h := newHarness(t, page, page, page)
	fn := h.functions()

	for _, call := range []func() error{
		func() error { _, err := fn.Activations(t.Context()); return err },
		func() error {
			_, err := fn.ActionActivations(t.Context(), ActionRef{Package: "-", Name: "handler"})
			return err
		},
		func() error { _, err := fn.TriggerActivations(t.Context(), "log-created"); return err },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	h.wantTails(
		"GET /ncf/api/v2/activations?platform=vpc&pageNo=1&pageSize=50",
		"GET /ncf/api/v2/packages/-/actions/handler/activations?platform=vpc&pageNo=1&pageSize=50",
		"GET /ncf/api/v2/triggers/log-created/activations?platform=vpc&pageNo=1&pageSize=50",
	)
}

// 실패는 4xx + apigw 공통 error 봉투다. HTTP 문장으로 뭉개지지 않고 코드가 보여야 한다.
func TestFunctionsErrorEnvelope(t *testing.T) {
	h := newHarness(t, rawStub(404, `{"error":{"errorCode":"80301","message":"ACTION_NOT_FOUND","details":"The action is not found."}}`))

	_, err := h.functions().Action(t.Context(), ActionRef{Package: "-", Name: "nope"})
	wantErr(t, err, "API error — 80301 / ACTION_NOT_FOUND / The action is not found.")
}

// 목록 계약은 빈 배열이다 — --json 이 null 을 내면 `jq '.[]'` 가 깨진다.
func TestFunctionsAllActionsEmptyIsArray(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"content": []any{}}),
		ok(map[string]any{"content": map[string]any{"actions": []any{}}}),
	)

	got, err := h.functions().AllActions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(got); string(b) != "[]" {
		t.Errorf("got %s", b)
	}
}
