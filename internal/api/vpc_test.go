package api

import "testing"

// VPC 계열의 봉투는 `{action}Response` 래퍼다. 커맨드가 스펙의 URI·쿼리를 만들어내고
// 이 래퍼를 언랩하는지 고정한다.

var testVPC = map[string]any{
	"vpcNo": "1234", "vpcName": "main", "ipv4CidrBlock": "10.0.0.0/16",
	"vpcStatus": map[string]any{"code": "RUN"},
}

var testSubnet = map[string]any{
	"subnetNo": "5678", "subnetName": "pub", "zoneCode": "KR-1", "subnet": "10.0.1.0/24",
	"subnetType": map[string]any{"code": "PUBLIC"},
	"usageType":  map[string]any{"code": "GEN"},
}

func vpcListStub(vpcs ...map[string]any) stub {
	return ok(map[string]any{"getVpcListResponse": map[string]any{"totalRows": len(vpcs), "vpcList": vpcs}})
}

func subnetListStub(subnets ...map[string]any) stub {
	return ok(map[string]any{"getSubnetListResponse": map[string]any{"totalRows": len(subnets), "subnetList": subnets}})
}

func TestVPCListWithSubnets(t *testing.T) {
	h := newHarness(t, vpcListStub(testVPC), subnetListStub(testSubnet))

	got, err := h.vpc().ListWithSubnets(t.Context(), "KR")
	if err != nil {
		t.Fatal(err)
	}

	// responseFormatType=json 은 실질 필수다 — 빠지면 XML 이 와서 파싱이 실패한다.
	h.wantTails(
		"GET /vpc/v2/getVpcList?regionCode=KR&responseFormatType=json",
		"GET /vpc/v2/getSubnetList?regionCode=KR&responseFormatType=json&vpcNo=1234",
	)
	if len(got) != 1 || Str(got[0], "vpcNo") != "1234" {
		t.Fatalf("got %v", got)
	}
	// 사람 출력은 들여쓰기로 붙이지만, 그 관계가 JSON 에서는 중첩이어야 한다.
	subs := AsObjs(got[0]["subnetList"])
	if len(subs) != 1 || Str(subs[0], "subnetNo") != "5678" {
		t.Fatalf("subnetList %v", got[0]["subnetList"])
	}
}

// 빈 결과는 안내 문구가 아니라 빈 배열이어야 한다 — nil 이면 --json 이 null 을 낸다.
func TestVPCListEmptyIsSlice(t *testing.T) {
	h := newHarness(t, vpcListStub())

	got, err := h.vpc().ListWithSubnets(t.Context(), "KR")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("got %#v, want 빈 슬라이스", got)
	}
}

// 서명과 URL 이 같은 문자열에서 나오므로 인코딩 누락은 401 이 아니라 엉뚱한 쿼리가 된다.
func TestVPCListEncodesRegionCode(t *testing.T) {
	h := newHarness(t, vpcListStub())

	if _, err := h.vpc().ListWithSubnets(t.Context(), "KR&x=1"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpc/v2/getVpcList?regionCode=KR%26x%3D1&responseFormatType=json")
}

func TestVPCRejectsErrorInBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"error": map[string]any{"errorCode": "200", "message": "Authentication Failed"},
	}))

	_, err := h.vpc().ListWithSubnets(t.Context(), "KR")
	wantErr(t, err, "API error — 200 / Authentication Failed")
}

// 검사 순서를 고정한다 — HTTP 검사가 먼저면 이 케이스가 'HTTP 401 — <원문>' 으로 뭉개진다.
func TestVPCPrefersBodyErrorOver4xx(t *testing.T) {
	h := newHarness(t, rawStub(401, `{"error":{"errorCode":"200","message":"Authentication Failed"}}`))

	_, err := h.vpc().ListWithSubnets(t.Context(), "KR")
	wantErr(t, err, "API error — 200 / Authentication Failed")
}

// responseFormatType 이 빠지면 XML 이 온다. JSON 이 아닌 본문은 HTTP 에러로 떨어져야 한다.
func TestVPCNonJSONBody(t *testing.T) {
	h := newHarness(t, rawStub(200, `<?xml version="1.0"?><getVpcListResponse/>`))

	_, err := h.vpc().ListWithSubnets(t.Context(), "KR")
	wantErr(t, err, "HTTP 200 — <?xml")
}

// subnetList 가 없는 응답도 null 이 아니라 빈 배열이어야 한다 — --json 의 계약이다.
func TestVPCMissingSubnetListIsEmptyArray(t *testing.T) {
	h := newHarness(t, vpcListStub(testVPC), ok(map[string]any{}))

	got, err := h.vpc().ListWithSubnets(t.Context(), "KR")
	if err != nil {
		t.Fatal(err)
	}
	subs, ok := got[0]["subnetList"].([]any)
	if !ok || subs == nil {
		t.Fatalf("subnetList = %#v", got[0]["subnetList"])
	}
	if len(subs) != 0 {
		t.Fatalf("subnetList = %v", subs)
	}
}

func listStub(action, key string, items ...map[string]any) stub {
	if items == nil {
		items = []map[string]any{}
	}
	return ok(map[string]any{action + "Response": map[string]any{"totalRows": len(items), key: items}})
}

// getRouteList 는 vpcNo 가 필수다 — 필터 없이 불러도 테이블의 vpcNo 가 실려야 한다.
func TestVPCRouteTables(t *testing.T) {
	h := newHarness(t,
		listStub("getRouteTableList", "routeTableList", map[string]any{"routeTableNo": "77", "vpcNo": "1234"}),
		listStub("getRouteList", "routeList", map[string]any{"destinationCidrBlock": "0.0.0.0/0"}),
		listStub("getRouteTableSubnetList", "subnetList", testSubnet),
	)

	got, err := h.vpc().RouteTables(t.Context(), "KR", "")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpc/v2/getRouteTableList?regionCode=KR&responseFormatType=json",
		"GET /vpc/v2/getRouteList?regionCode=KR&responseFormatType=json&vpcNo=1234&routeTableNo=77",
		"GET /vpc/v2/getRouteTableSubnetList?regionCode=KR&responseFormatType=json&routeTableNo=77",
	)
	if len(got) != 1 || len(AsObjs(got[0]["routeList"])) != 1 || len(AsObjs(got[0]["subnetList"])) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestVPCRouteTablesEncodesVpcNo(t *testing.T) {
	h := newHarness(t, listStub("getRouteTableList", "routeTableList"))

	got, err := h.vpc().RouteTables(t.Context(), "KR", "1&x")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpc/v2/getRouteTableList?regionCode=KR&responseFormatType=json&vpcNo=1%26x")
	if got == nil {
		t.Fatal("빈 결과가 nil 이다 — --json 이 null 을 낸다")
	}
}

// NACL→subnet 조회 API 가 없어 subnet 목록의 networkAclNo 로 묶는다.
func TestVPCNetworkACLs(t *testing.T) {
	other := map[string]any{"subnetNo": "9", "networkAclNo": "other"}
	mine := map[string]any{"subnetNo": "5678", "networkAclNo": "42"}
	h := newHarness(t,
		listStub("getNetworkAclList", "networkAclList", map[string]any{"networkAclNo": "42"}),
		listStub("getSubnetList", "subnetList", other, mine),
		listStub("getNetworkAclRuleList", "networkAclRuleList", map[string]any{"priority": 1}),
	)

	got, err := h.vpc().NetworkACLs(t.Context(), "KR", "1234")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpc/v2/getNetworkAclList?regionCode=KR&responseFormatType=json&vpcNo=1234",
		"GET /vpc/v2/getSubnetList?regionCode=KR&responseFormatType=json&vpcNo=1234",
		"GET /vpc/v2/getNetworkAclRuleList?regionCode=KR&responseFormatType=json&networkAclNo=42",
	)
	subs := AsObjs(got[0]["subnetList"])
	if len(subs) != 1 || Str(subs[0], "subnetNo") != "5678" {
		t.Fatalf("subnetList %v", got[0]["subnetList"])
	}
	if len(AsObjs(got[0]["networkAclRuleList"])) != 1 {
		t.Fatalf("networkAclRuleList %v", got[0]["networkAclRuleList"])
	}
}

// getNatGatewayInstanceList 는 vpcNo 를 받지 않는다(넘기면 무시된다) — 요청에 싣지 않고 결과를 거른다.
func TestVPCNatGatewaysFiltersVpcNoLocally(t *testing.T) {
	h := newHarness(t, listStub("getNatGatewayInstanceList", "natGatewayInstanceList",
		map[string]any{"natGatewayInstanceNo": "a", "vpcNo": "1234"},
		map[string]any{"natGatewayInstanceNo": "b", "vpcNo": "9999"},
	))

	got, err := h.vpc().NatGateways(t.Context(), "KR", "1234")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpc/v2/getNatGatewayInstanceList?regionCode=KR&responseFormatType=json")
	if len(got) != 1 || Str(got[0], "natGatewayInstanceNo") != "a" {
		t.Fatalf("got %v", got)
	}
}

func TestVPCPeerings(t *testing.T) {
	h := newHarness(t, listStub("getVpcPeeringInstanceList", "vpcPeeringInstanceList"))

	got, err := h.vpc().Peerings(t.Context(), "KR")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpc/v2/getVpcPeeringInstanceList?regionCode=KR&responseFormatType=json")
	if got == nil || len(got) != 0 {
		t.Fatalf("got %#v, want 빈 슬라이스", got)
	}
}

// 없는 vpcNo 는 200 빈 목록이 아니라 400 + responseError 로 온다(getNetworkAclList 실측).
func TestVPCResponseError(t *testing.T) {
	h := newHarness(t, rawStub(400, `{"responseError":{"returnCode":"1000034","returnMessage":"You do not have permission to VPC"}}`))

	_, err := h.vpc().NetworkACLs(t.Context(), "KR", "1")
	wantErr(t, err, "API error — 1000034 You do not have permission to VPC")
}

const vq = "?regionCode=KR&responseFormatType=json"

// 상세 API 는 목록과 같은 {key} 배열을 준다. 번호 경로가 스펙의 URI·파라미터를 만드는지 고정한다.
func TestVPCResolveByNumber(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resolve func(*VPC) (map[string]any, error)
		action  string
		key     string
		param   string
	}{
		{"subnet", func(v *VPC) (map[string]any, error) { return v.ResolveSubnet(t.Context(), "KR", "5678") },
			"getSubnetDetail", "subnetList", "&subnetNo=5678"},
		{"nat", func(v *VPC) (map[string]any, error) { return v.ResolveNatGateway(t.Context(), "KR", "5678") },
			"getNatGatewayInstanceDetail", "natGatewayInstanceList", "&natGatewayInstanceNo=5678"},
		{"peering", func(v *VPC) (map[string]any, error) { return v.ResolvePeering(t.Context(), "KR", "5678") },
			"getVpcPeeringInstanceDetail", "vpcPeeringInstanceList", "&vpcPeeringInstanceNo=5678"},
		{"group", func(v *VPC) (map[string]any, error) { return v.ResolveDenyAllowGroup(t.Context(), "KR", "5678") },
			"getNetworkAclDenyAllowGroupDetail", "networkAclDenyAllowGroupList", "&networkAclDenyAllowGroupNo=5678"},
	} {
		h := newHarness(t, listStub(tc.action, tc.key, map[string]any{"vpcNo": "1234"}))
		got, err := tc.resolve(h.vpc())
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		h.wantTails("GET /vpc/v2/" + tc.action + vq + tc.param)
		if Str(got, "vpcNo") != "1234" {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// 없는 번호는 에러가 아니라 200 + 빈 목록으로 온다(실측, 7개 상세 전부).
func TestVPCResolveMissingNumber(t *testing.T) {
	h := newHarness(t, listStub("getVpcDetail", "vpcList"))

	_, err := h.vpc().ResolveVPC(t.Context(), "KR", "1")
	h.wantTails("GET /vpc/v2/getVpcDetail" + vq + "&vpcNo=1")
	wantErr(t, err, "VPC '1' 없음 — 'ncp vpc list' 로 확인")
}

func TestVPCResolveVPCAttachesSubnets(t *testing.T) {
	h := newHarness(t, listStub("getVpcDetail", "vpcList", testVPC), subnetListStub())

	got, err := h.vpc().ResolveVPC(t.Context(), "KR", "1234")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpc/v2/getVpcDetail"+vq+"&vpcNo=1234",
		"GET /vpc/v2/getSubnetList"+vq+"&vpcNo=1234",
	)
	// vpc list 원소와 같은 모양 — 비어도 null 이 아니라 빈 배열이다.
	if subs, ok := got["subnetList"].([]map[string]any); !ok || subs == nil {
		t.Fatalf("subnetList = %#v", got["subnetList"])
	}
}

// 목록 원소와 상세가 같은 타입이라 이름 경로는 상세 API 를 부르지 않는다.
func TestVPCResolveRouteTableByNameSkipsDetail(t *testing.T) {
	h := newHarness(t,
		listStub("getRouteTableList", "routeTableList",
			map[string]any{"routeTableNo": "77", "routeTableName": "priv", "vpcNo": "1234"},
			map[string]any{"routeTableNo": "78", "routeTableName": "pub", "vpcNo": "1234"}),
		listStub("getRouteList", "routeList", map[string]any{"destinationCidrBlock": "0.0.0.0/0"}),
		listStub("getRouteTableSubnetList", "subnetList", testSubnet),
	)

	got, err := h.vpc().ResolveRouteTable(t.Context(), "KR", "priv")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpc/v2/getRouteTableList"+vq,
		"GET /vpc/v2/getRouteList"+vq+"&vpcNo=1234&routeTableNo=77",
		"GET /vpc/v2/getRouteTableSubnetList"+vq+"&routeTableNo=77",
	)
	if len(AsObjs(got["routeList"])) != 1 || len(AsObjs(got["subnetList"])) != 1 {
		t.Fatalf("got %v", got)
	}
}

// NACL 상세에도 규칙·subnet 이 없다 — 그 NACL 의 VPC subnet 중 networkAclNo 가 같은 것만 붙인다.
func TestVPCResolveNetworkACLByNumber(t *testing.T) {
	h := newHarness(t,
		listStub("getNetworkAclDetail", "networkAclList", map[string]any{"networkAclNo": "42", "vpcNo": "1234"}),
		listStub("getSubnetList", "subnetList",
			map[string]any{"subnetNo": "9", "networkAclNo": "other"},
			map[string]any{"subnetNo": "5678", "networkAclNo": "42"}),
		listStub("getNetworkAclRuleList", "networkAclRuleList", map[string]any{"priority": 1}),
	)

	got, err := h.vpc().ResolveNetworkACL(t.Context(), "KR", "42")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpc/v2/getNetworkAclDetail"+vq+"&networkAclNo=42",
		"GET /vpc/v2/getSubnetList"+vq+"&vpcNo=1234",
		"GET /vpc/v2/getNetworkAclRuleList"+vq+"&networkAclNo=42",
	)
	subs := AsObjs(got["subnetList"])
	if len(subs) != 1 || Str(subs[0], "subnetNo") != "5678" || len(AsObjs(got["networkAclRuleList"])) != 1 {
		t.Fatalf("got %v", got)
	}
}

// 문서 응답 예시에서 ipList 는 상세에만 있다 — 이름으로 고른 뒤에도 상세를 부른다.
func TestVPCResolveDenyAllowGroupByName(t *testing.T) {
	h := newHarness(t,
		listStub("getNetworkAclDenyAllowGroupList", "networkAclDenyAllowGroupList",
			map[string]any{"networkAclDenyAllowGroupNo": "40", "networkAclDenyAllowGroupName": "blocked"}),
		listStub("getNetworkAclDenyAllowGroupDetail", "networkAclDenyAllowGroupList",
			map[string]any{"networkAclDenyAllowGroupNo": "40", "ipList": []string{"10.0.0.1"}}),
	)

	got, err := h.vpc().ResolveDenyAllowGroup(t.Context(), "KR", "blocked")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpc/v2/getNetworkAclDenyAllowGroupList"+vq,
		"GET /vpc/v2/getNetworkAclDenyAllowGroupDetail"+vq+"&networkAclDenyAllowGroupNo=40",
	)
	if ips := StrList(got, "ipList"); len(ips) != 1 {
		t.Fatalf("ipList %v", got["ipList"])
	}
}

func TestVPCDenyAllowGroupsVpcFilter(t *testing.T) {
	h := newHarness(t, listStub("getNetworkAclDenyAllowGroupList", "networkAclDenyAllowGroupList"))

	got, err := h.vpc().DenyAllowGroups(t.Context(), "KR", "1234")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpc/v2/getNetworkAclDenyAllowGroupList" + vq + "&vpcNo=1234")
	if got == nil {
		t.Fatal("빈 결과가 nil 이다 — --json 이 null 을 낸다")
	}
}

// subnet 이름은 VPC 가 다르면 겹친다 — 첫 번째를 고르지 않고 vpcNo 와 함께 번호를 보여 준다.
func TestVPCResolveDuplicateNameShowsVpcNo(t *testing.T) {
	h := newHarness(t, listStub("getSubnetList", "subnetList",
		map[string]any{"subnetNo": "11", "subnetName": "app", "vpcNo": "1"},
		map[string]any{"subnetNo": "22", "subnetName": "app", "vpcNo": "2"}))

	_, err := h.vpc().ResolveSubnet(t.Context(), "KR", "app")
	wantErr(t, err, "subnet 'app' 가 2개 — subnetNo 로 지정할 것:\n  11 vpcNo=1\n  22 vpcNo=2")
}
