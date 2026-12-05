package api

import (
	"strings"
	"testing"
)

const (
	testAccountID = "89b556d0-1234-4abc-8def-0123456789ab"
	testPolicyID  = "24f1aa30-5678-4abc-8def-0123456789ab"
)

var testAccount = map[string]any{
	"subAccountId": testAccountID, "loginId": "deploy-bot", "name": "배포봇",
	"active": true, "canAPIGatewayAccess": true, "canConsoleAccess": false,
	"createTime": "2026-08-21T00:00:00Z",
}

func pageStub(isLast bool, items ...map[string]any) stub {
	return ok(map[string]any{
		"page": 0, "totalPages": 1, "totalItems": len(items), "isLast": isLast, "items": items,
	})
}

func TestNormalizeRoleType(t *testing.T) {
	for in, want := range map[string]string{
		"server": "Server", "ACCOUNT": "Account", "Service": "Service", "SERVER": "Server",
	} {
		got, err := NormalizeRoleType(in)
		if err != nil || got != want {
			t.Errorf("NormalizeRoleType(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// SSO 역할은 Ncloud Single Sign-On 서비스에서만 만들 수 있어 여기 없다.
	for _, bad := range []string{"sso", "user", ""} {
		_, err := NormalizeRoleType(bad)
		wantErr(t, err, "Server|Account|Service")
	}
}

// page 는 0-base 다 — Secret Manager 의 pageNo 는 1-base 라 복사해 오면 첫 페이지를 두 번 읽는다.
func TestSubAccountListPaginatesZeroBase(t *testing.T) {
	second := map[string]any{"subAccountId": testPolicyID, "loginId": "audit-bot"}
	h := newHarness(t, pageStub(false, testAccount), pageStub(true, second))

	got, err := h.sub().Accounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /api/v1/sub-accounts?page=0&size=100",
		"GET /api/v1/sub-accounts?page=1&size=100",
	)
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

// isLast 가 안 오는 응답 변형에서 무한 루프가 되지 않게, 마지막 판정을 보수적으로 한다.
func TestSubAccountListStopsWithoutIsLast(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"items": []any{testAccount}}))

	got, err := h.sub().Accounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	h.wantTails("GET /api/v1/sub-accounts?page=0&size=100")
}

// searchWord 검색은 부분 일치라 정확 일치로 다시 거른다.
func TestSubAccountResolvesLoginIDExactly(t *testing.T) {
	near := map[string]any{"subAccountId": testPolicyID, "loginId": "deploy-bot-2"}
	h := newHarness(t, pageStub(true, near, testAccount))

	id, err := h.sub().ResolveAccountID(t.Context(), "deploy-bot")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/sub-accounts?searchColumn=loginId&searchWord=deploy-bot&page=0&size=100")
	if id != testAccountID {
		t.Fatalf("id = %q", id)
	}
}

func TestSubAccountResolveByUUIDSkipsList(t *testing.T) {
	h := newHarness(t, ok([]any{}))

	svc := h.sub()
	id, err := svc.ResolveAccountID(t.Context(), testAccountID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Keys(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/sub-accounts/" + testAccountID + "/access-keys")
}

func TestSubAccountResolveRequiresRef(t *testing.T) {
	h := newHarness(t)
	_, err := h.sub().ResolveAccountID(t.Context(), "")
	wantErr(t, err, "loginId 또는 subAccountId 가 필요하다")
	_, err = h.sub().ResolveRoleID(t.Context(), "")
	wantErr(t, err, "role 이름 또는 roleNo 가 필요하다")
	_, err = h.sub().ResolvePolicyID(t.Context(), "")
	wantErr(t, err, "policy 이름 또는 policyId 가 필요하다")
	if len(h.calls) != 0 {
		t.Errorf("요청 전에 거부해야 한다: %v", h.tails())
	}
}

// 콘솔 없는 API 전용 계정. false 필드가 바디에서 빠지면 조건부 필수인 password 를 요구받는다.
func TestSubAccountCreateBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"id": testAccountID, "success": true, "generatedPassword": "hunter2secret"}))

	if _, err := h.sub().CreateAccount(t.Context(), "deploy-bot", "배포봇", "ci deploy"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/sub-accounts")
	h.wantBody(0, `{"loginId":"deploy-bot","name":"배포봇","canAPIGatewayAccess":true,`+
		`"canConsoleAccess":false,"needPasswordGenerate":true,"needPasswordReset":false,"memo":"ci deploy"}`)
}

func TestSubAccountCreateOmitsEmptyMemo(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"id": testAccountID, "success": true}))

	if _, err := h.sub().CreateAccount(t.Context(), "deploy-bot", "배포봇", ""); err != nil {
		t.Fatal(err)
	}
	h.wantBody(0, `{"loginId":"deploy-bot","name":"배포봇","canAPIGatewayAccess":true,`+
		`"canConsoleAccess":false,"needPasswordGenerate":true,"needPasswordReset":false}`)
}

func TestSubAccountKeyOps(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true}))
	if err := h.sub().DeleteKey(t.Context(), testAccountID, "ncp_iam_BPASKR000000"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/sub-accounts/" + testAccountID + "/access-keys")
	h.wantBody(0, `{"accessKey":"ncp_iam_BPASKR000000"}`)

	h = newHarness(t, ok(map[string]any{"success": true}))
	if err := h.sub().SetKeyState(t.Context(), testAccountID, "ncp_iam_X", false); err != nil {
		t.Fatal(err)
	}
	h.wantTails("PUT /api/v1/sub-accounts/" + testAccountID + "/access-keys")
	h.wantBody(0, `{"accessKey":"ncp_iam_X","active":false}`)
}

func TestSubAccountPolicyAdd(t *testing.T) {
	h := newHarness(t,
		pageStub(true, map[string]any{
			"policyId": testPolicyID, "policyName": "NCP_VPC_VIEWER", "policyType": "SYSTEM_MANAGED",
		}),
		ok(map[string]any{"success": true, "id": testAccountID}),
	)

	svc := h.sub()
	ids, err := svc.ResolvePolicyIDs(t.Context(), []string{"NCP_VPC_VIEWER"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetAccountPolicies(t.Context(), testAccountID, ids, true); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /api/v1/policies?searchColumn=policyName&searchWord=NCP_VPC_VIEWER&page=0&size=100",
		"POST /api/v1/sub-accounts/"+testAccountID+"/policies",
	)
	h.wantBody(1, `{"policyIdList":["`+testPolicyID+`"]}`)
}

func TestSubAccountPolicyRemoveUsesDelete(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true}))

	if err := h.sub().SetRolePolicies(t.Context(), testAccountID, []string{testPolicyID}, false); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/roles/" + testAccountID + "/policies")
	h.wantBody(0, `{"policyIdList":["`+testPolicyID+`"]}`)
}

// 관리형과 사용자 정의 정책의 이름이 겹치면 어느 권한을 줬는지 모르는 채로 성공한다.
func TestSubAccountAmbiguousPolicyFails(t *testing.T) {
	h := newHarness(t, pageStub(true,
		map[string]any{"policyId": testPolicyID, "policyName": "my-policy", "policyType": "SYSTEM_MANAGED"},
		map[string]any{"policyId": testAccountID, "policyName": "my-policy", "policyType": "USER_CREATED"},
	))

	_, err := h.sub().ResolvePolicyID(t.Context(), "my-policy")
	wantErr(t, err, "policy 'my-policy' 가 2개 — policyId 로 지정할 것:")
	wantErr(t, err, "\n  "+testPolicyID+" [SYSTEM_MANAGED]")
}

func TestSubAccountMissingPolicyHintNamesRef(t *testing.T) {
	h := newHarness(t, pageStub(true))

	_, err := h.sub().ResolvePolicyID(t.Context(), "nope")
	wantErr(t, err, "policy 'nope' 없음 — 'ncp subaccount policies nope' 로 확인")
}

// sessionExpirationSec 은 Account 타입만 필수이고 다른 타입은 거부된다(에러 9002).
// 조건부 필수의 방향이 secret create 와 반대다.
func TestSubAccountRoleCreateSessionOnlyForAccount(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true, "id": testAccountID}))
	if _, err := h.sub().CreateRole(t.Context(), "console-role", "Account", "콘솔 위임"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/roles")
	h.wantBody(0, `{"roleName":"console-role","roleType":"Account","sessionExpirationSec":3600,"descCont":"콘솔 위임"}`)

	h = newHarness(t, ok(map[string]any{"success": true, "id": testAccountID}))
	if _, err := h.sub().CreateRole(t.Context(), "svc-role", "Service", ""); err != nil {
		t.Fatal(err)
	}
	h.wantBody(0, `{"roleName":"svc-role","roleType":"Service"}`)
}

func TestSubAccountRolesSearchQuery(t *testing.T) {
	h := newHarness(t, pageStub(true))

	if _, err := h.sub().Roles(t.Context(), "deploy"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/roles?searchColumn=roleName&searchWord=deploy&page=0&size=100")
}

// 상태 설정은 바디가 아니라 **쿼리** active 다 (suspendrole §요청 쿼리 파라미터).
// 바디로 보내면 쿼리가 비어 필수 파라미터 누락이 된다.
func TestSubAccountRoleStateUsesQuery(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true}))
	if err := h.sub().SetRoleState(t.Context(), testAccountID, true); err != nil {
		t.Fatal(err)
	}
	h.wantTails("PUT /api/v1/roles/" + testAccountID + "/enable?active=true")
	h.wantBody(0, "")

	h = newHarness(t, ok(map[string]any{"success": true}))
	if err := h.sub().SetRoleState(t.Context(), testAccountID, false); err != nil {
		t.Fatal(err)
	}
	h.wantTails("PUT /api/v1/roles/" + testAccountID + "/enable?active=false")
}

func TestSubAccountDeleteRole(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true}))

	if err := h.sub().DeleteRole(t.Context(), testAccountID); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/roles/" + testAccountID)
}

// 개요 §응답 상태 코드가 HTTP 200 에 실패("최대 허용값을 초과하였습니다")를 실을 수 있다고
// 명시한다 — 상태코드만 보면 삭제 실패가 성공 메시지가 된다.
func TestSubAccountRejectsSuccessFalse(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": false, "message": "최대 허용값을 초과하였습니다."}))

	err := h.sub().DeleteAccount(t.Context(), testAccountID)
	wantErr(t, err, "API error — 최대 허용값을 초과하였습니다.")
}

func TestSubAccountRejectsErrorCode(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"errorCode": 904, "message": "유효하지 않은 API Key입니다."}))

	_, err := h.sub().Groups(t.Context())
	wantErr(t, err, "API error — 904 유효하지 않은 API Key입니다.")
}

// errorCode 만 오고 message 가 없으면 코드만 찍는다.
func TestSubAccountErrorCodeWithoutMessage(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"errorCode": 904}))

	_, err := h.sub().Groups(t.Context())
	wantErr(t, err, "API error — 904")
	if got := err.Error(); got != "API error — 904" {
		t.Errorf("got %q", got)
	}
}

func TestSubAccountKeysReturnsBareArray(t *testing.T) {
	h := newHarness(t, ok([]any{
		map[string]any{"accessKey": "ncp_iam_X", "active": true, "createTime": "2026-08-21T00:00:00Z"},
	}))

	keys, err := h.sub().Keys(t.Context(), testAccountID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || Str(keys[0], "accessKey") != "ncp_iam_X" {
		t.Fatalf("got %v", keys)
	}
}

// 역할 정책 할당은 계정 경로가 아니라 /roles 경로로 POST 한다.
func TestSubAccountRolePolicyAddPath(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true}))

	if err := h.sub().SetRolePolicies(t.Context(), testAccountID, []string{testPolicyID}, true); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/roles/" + testAccountID + "/policies")
	h.wantBody(0, `{"policyIdList":["`+testPolicyID+`"]}`)
}

// 계정 정책 해제는 같은 바디에 DELETE 다.
func TestSubAccountAccountPolicyRemovePath(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true}))

	if err := h.sub().SetAccountPolicies(t.Context(), testAccountID, []string{testPolicyID}, false); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/sub-accounts/" + testAccountID + "/policies")
}

// ResolvePolicyIDs 는 정책마다 목록을 조회한다 — API 가 배열을 받으므로 할당은 한 번이다.
func TestSubAccountResolvesEachPolicy(t *testing.T) {
	h := newHarness(t,
		pageStub(true, map[string]any{"policyId": "p1", "policyName": "A", "policyType": "SYSTEM_MANAGED"}),
		pageStub(true, map[string]any{"policyId": "p2", "policyName": "B", "policyType": "SYSTEM_MANAGED"}),
	)

	ids, err := h.sub().ResolvePolicyIDs(t.Context(), []string{"A", "B"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "p1" || ids[1] != "p2" {
		t.Fatalf("ids = %v", ids)
	}
}

const testPolicyJSON = `{
  "policyName": "sample-bucket-rw",
  "permissions": [{
    "effect": "Allow",
    "targets": [{"product": "NcloudStorage", "actions": ["View*", "Change*"],
                 "resourceNrns": ["nrn:PUB:NcloudStorage:KR:1234567:Bucket/00000000-0000-4000-8000-000000000001"]}],
    "condition": {"DateLessThan": {"ncp:epochTime": [1893456000123]}}
  }],
  "tags": {"env": "prod"}
}`

func mustPolicy(t *testing.T, src string) PolicyBody {
	t.Helper()
	b, err := ParsePolicyBody(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 필드 순서·omitempty·condition 의 연산자→키→값 중첩이 문서의 요청 바디 그대로 나가야 한다.
func TestSubAccountCreatePolicyBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"policyId": testPolicyID, "policyName": "sample-bucket-rw",
		"validationResult": map[string]any{"details": []any{}, "success": true},
	}))

	if _, err := h.sub().CreatePolicy(t.Context(), mustPolicy(t, testPolicyJSON)); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/policies")
	h.wantBody(0, `{"policyName":"sample-bucket-rw","permissions":[{"effect":"Allow","targets":[{"product":"NcloudStorage",`+
		`"actions":["View*","Change*"],"resourceNrns":["nrn:PUB:NcloudStorage:KR:1234567:Bucket/00000000-0000-4000-8000-000000000001"]}],`+
		`"condition":{"DateLessThan":{"ncp:epochTime":[1893456000123]}}}],"tags":{"env":"prod"}}`)
}

func TestSubAccountCreatePolicyWithoutIDFails(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"validationResult": map[string]any{"success": false, "details": []any{map[string]any{"type": "ERROR", "code": "iam.policy.invalidProduct"}}},
	}))

	_, err := h.sub().CreatePolicy(t.Context(), mustPolicy(t, testPolicyJSON))
	wantErr(t, err, "정책이 생성되지 않았다 — ")
	wantErr(t, err, "iam.policy.invalidProduct")
}

// 오타 필드를 조용히 버리면 condition 이 빠진, 의도보다 넓은 정책이 생성까지 성공한다.
func TestParsePolicyBodyRejectsUnknownFieldsAndTrailingContent(t *testing.T) {
	_, err := ParsePolicyBody(strings.NewReader(`{"policyName":"p","permissions":[{"effect":"Allow","targets":[],"conditon":{}}]}`))
	wantErr(t, err, `unknown field "conditon"`)

	_, err = ParsePolicyBody(strings.NewReader(`{"policyName":"p","permissions":[]} {"policyName":"q"}`))
	wantErr(t, err, "객체 하나만 둔다")
}

// 유효하지 않은 정책의 { success: false } 는 실패가 아니라 확인 결과다. URI 는 문서 curl 예시가
// 아니라 요청 형식 표의 단수형이고, 유효성 확인 바디에는 tags 가 없다.
func TestSubAccountValidatePolicyReturnsInvalidResult(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"success": false,
		"details": []any{map[string]any{"type": "ERROR", "code": "iam.policy.invalidAction"}},
	}))

	d, err := h.sub().ValidatePolicy(t.Context(), mustPolicy(t, testPolicyJSON))
	if err != nil {
		t.Fatal(err)
	}
	if Bool(d, "success") || len(Objs(d, "details")) != 1 {
		t.Fatalf("got %v", d)
	}
	h.wantTails("POST /api/v1/policy/validation")
	if strings.Contains(h.calls[0].Body, "tags") {
		t.Errorf("tags 가 실렸다: %s", h.calls[0].Body)
	}
}

func TestSubAccountPolicyGetAsksForPermissions(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"policyId": testPolicyID}))

	if _, err := h.sub().Policy(t.Context(), testPolicyID); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/policies/" + testPolicyID + "?withPermissions=true")
}

// 정책 삭제의 성공 응답은 { success } 없는 빈 본문 200 이다. 실패는 여전히 errorCode 로 온다.
func TestSubAccountDeletePolicyAcceptsEmptyOK(t *testing.T) {
	h := newHarness(t, rawStub(200, ""))
	if err := h.sub().DeletePolicy(t.Context(), testPolicyID); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/policies/" + testPolicyID)

	h = newHarness(t, rawStub(400, `{"errorCode":404,"message":"등록되지 않은 정책입니다."}`))
	err := h.sub().DeletePolicy(t.Context(), testPolicyID)
	wantErr(t, err, "404 등록되지 않은 정책입니다.")

	h = newHarness(t, rawStub(500, ""))
	wantErr(t, h.sub().DeletePolicy(t.Context(), testPolicyID), "500")
}

// 수정 바디에는 policyName·tags 가 없다. tags 는 조용히 버리지 않고 요청 전에 거부한다.
func TestSubAccountUpdatePolicyBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"policyId": testPolicyID, "validationResult": map[string]any{"details": []any{}, "success": true},
	}))
	body := mustPolicy(t, `{"policyName":"sample-bucket-rw","description":"sample only","permissions":[{"effect":"Allow",
		"targets":[{"product":"NcloudStorage","actions":["*"],"resourceNrns":["nrn:b"]}]}]}`)
	if _, err := h.sub().UpdatePolicy(t.Context(), testPolicyID, body); err != nil {
		t.Fatal(err)
	}
	h.wantTails("PUT /api/v1/policies/" + testPolicyID)
	h.wantBody(0, `{"description":"sample only","permissions":[{"effect":"Allow","targets":[{"product":"NcloudStorage",`+
		`"actions":["*"],"resourceNrns":["nrn:b"]}]}]}`)

	h = newHarness(t)
	_, err := h.sub().UpdatePolicy(t.Context(), testPolicyID, mustPolicy(t, testPolicyJSON))
	wantErr(t, err, "tags 는 정책 수정으로 바꿀 수 없다")
	if len(h.calls) != 0 {
		t.Errorf("요청 전에 거부해야 한다: %v", h.tails())
	}
}

// 서버는 condition 값으로 단일 문자열도 받는다 — 배열만 받게 하면 유효한 정책을 로컬에서 막는다.
func TestParsePolicyBodyPassesScalarConditionValue(t *testing.T) {
	b := mustPolicy(t, `{"policyName":"p","permissions":[{"effect":"Allow","targets":[],
		"condition":{"StringEquals":{"ncp:principalName":"abc"}}}]}`)
	h := newHarness(t, ok(map[string]any{"success": true}))
	if _, err := h.sub().ValidatePolicy(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	h.wantBody(0, `{"policyName":"p","permissions":[{"effect":"Allow","targets":[],"condition":{"StringEquals":{"ncp:principalName":"abc"}}}]}`)
}

const testGroupID = "5c0e2a40-9abc-4abc-8def-0123456789ab"

// 연결 계열은 대상마다 [{ success, id, name }] 배열로 답한다. 객체만 보면 원소의 실패가 성공이 된다.
func TestSubAccountRejectsSuccessFalseInArray(t *testing.T) {
	h := newHarness(t, ok([]any{
		map[string]any{"success": true, "id": testPolicyID},
		map[string]any{"success": false, "id": testAccountID, "message": "서브 계정당 최대 10개 그룹에 소속 가능합니다."},
	}))

	err := h.sub().SetGroupMembers(t.Context(), testGroupID, []string{testPolicyID, testAccountID}, true)
	wantErr(t, err, "API error — 서브 계정당 최대 10개 그룹에 소속 가능합니다.")
}

// 그룹 목록에는 검색 파라미터가 없어 전체를 받아 정확 일치로 고른다.
func TestSubAccountResolvesGroupByExactName(t *testing.T) {
	h := newHarness(t, pageStub(true,
		map[string]any{"groupId": testPolicyID, "groupName": "devs-ops"},
		map[string]any{"groupId": testGroupID, "groupName": "devs"},
	))

	id, err := h.sub().ResolveGroupID(t.Context(), "devs")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /api/v1/groups?page=0&size=100")
	if id != testGroupID {
		t.Fatalf("id = %q", id)
	}
}

// 그룹 이름의 중복 생성 가능 여부는 문서에 없다 — 겹치면 어느 그룹을 바꿨는지 모르는 채로 성공한다.
func TestSubAccountAmbiguousGroupFails(t *testing.T) {
	h := newHarness(t, pageStub(true,
		map[string]any{"groupId": testPolicyID, "groupName": "devs"},
		map[string]any{"groupId": testGroupID, "groupName": "devs"},
	))

	_, err := h.sub().ResolveGroupID(t.Context(), "devs")
	wantErr(t, err, "group 'devs' 가 2개 — groupId 로 지정할 것:")
	wantErr(t, err, "\n  "+testGroupID)

	h = newHarness(t)
	_, err = h.sub().ResolveGroupID(t.Context(), "")
	wantErr(t, err, "group 이름 또는 groupId 가 필요하다")
}

// 그룹 생성은 tags 없이 이름만 보낸다.
func TestSubAccountGroupCreateAndDelete(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"success": true, "id": testGroupID}))
	d, err := h.sub().CreateGroup(t.Context(), "devs")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/groups")
	h.wantBody(0, `{"groupName":"devs"}`)
	if Str(d, "id") != testGroupID {
		t.Fatalf("got %v", d)
	}

	h = newHarness(t, ok(map[string]any{"success": true}))
	if err := h.sub().DeleteGroup(t.Context(), testGroupID); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/groups/" + testGroupID)
	h.wantBody(0, "")
}

// 그룹 기준 API 다 — 서브 계정 기준 API 는 경로가 /sub-accounts/{id}/groups 이고 바디가 groupIdList 다.
func TestSubAccountGroupMembersPathAndBody(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"success": true, "id": testAccountID}}))
	if err := h.sub().SetGroupMembers(t.Context(), testGroupID, []string{testAccountID}, true); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/groups/" + testGroupID + "/sub-accounts")
	h.wantBody(0, `{"subAccountIdList":["`+testAccountID+`"]}`)

	h = newHarness(t, ok([]any{map[string]any{"success": true, "id": testAccountID}}))
	if err := h.sub().SetGroupMembers(t.Context(), testGroupID, []string{testAccountID}, false); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/groups/" + testGroupID + "/sub-accounts")
	h.wantBody(0, `{"subAccountIdList":["`+testAccountID+`"]}`)
}

func TestSubAccountGroupPoliciesPathAndBody(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"success": true, "id": testPolicyID, "name": "addPolicy"}}))
	if err := h.sub().SetGroupPolicies(t.Context(), testGroupID, []string{testPolicyID}, true); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/groups/" + testGroupID + "/policies")
	h.wantBody(0, `{"policyIdList":["`+testPolicyID+`"]}`)

	h = newHarness(t, ok([]any{map[string]any{"success": true, "id": testPolicyID, "name": "removePolicy"}}))
	if err := h.sub().SetGroupPolicies(t.Context(), testGroupID, []string{testPolicyID}, false); err != nil {
		t.Fatal(err)
	}
	h.wantTails("DELETE /api/v1/groups/" + testGroupID + "/policies")
}

// 최종 접속 조회만 prefix 가 /sub-accounts 가 아니라 /users 다.
func TestSubAccountAccessReadPaths(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"subAccountId": testAccountID, "useConsolePermitIp": false}),
		ok(map[string]any{"useApiAllowSource": false, "apiAllowSources": []any{}}),
		ok(map[string]any{"subAccountId": testAccountID, "unusedDays": 0}),
		ok(map[string]any{"groupId": testGroupID}),
	)
	svc := h.sub()
	for _, get := range []func() (map[string]any, error){
		func() (map[string]any, error) { return svc.ConsoleAccessRule(t.Context(), testAccountID) },
		func() (map[string]any, error) { return svc.APIAccessRule(t.Context(), testAccountID) },
		func() (map[string]any, error) { return svc.LastAccessSummary(t.Context(), testAccountID) },
		func() (map[string]any, error) { return svc.Group(t.Context(), testGroupID) },
	} {
		if _, err := get(); err != nil {
			t.Fatal(err)
		}
	}
	h.wantTails(
		"GET /api/v1/sub-accounts/"+testAccountID+"/access-rules/console",
		"GET /api/v1/sub-accounts/"+testAccountID+"/access-rules/api",
		"GET /api/v1/users/"+testAccountID+"/last-access-summary",
		"GET /api/v1/groups/"+testGroupID,
	)
}
