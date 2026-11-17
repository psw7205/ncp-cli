package api

import (
	"fmt"
	"testing"
)

// Server API 는 VPC 와 같은 `{action}Response` 래퍼다. 목록 페이지네이션과 ACG 규칙 변경의
// 쿼리 형태를 고정한다 — 규칙 변경은 실계정에서 시험하지 않으므로 여기가 유일한 검증이다.

const vsQ = "?regionCode=KR&responseFormatType=json"

func vsList(action, key string, items ...map[string]any) stub {
	return ok(map[string]any{action + "Response": map[string]any{"totalRows": len(items), key: items}})
}

var testACG = map[string]any{"accessControlGroupNo": "330562", "accessControlGroupName": "nks-acg", "vpcNo": "131974"}

// pageNo 는 1 부터다(0 은 ACG·NIC 에서 빈 페이지). 종료는 짧은 페이지로 본다 — 서버 목록의
// totalRows 는 페이지 건수라 믿을 수 없다.
func TestVServerListAllPagesUntilShortPage(t *testing.T) {
	full := make([]map[string]any, vserverPageSize)
	for i := range full {
		full[i] = map[string]any{"accessControlGroupNo": fmt.Sprint(i)}
	}
	h := newHarness(t,
		vsList("getAccessControlGroupList", "accessControlGroupList", full...),
		vsList("getAccessControlGroupList", "accessControlGroupList", testACG))

	got, err := h.vserver().ACGs(t.Context(), "131974")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vserver/v2/getAccessControlGroupList"+vsQ+"&vpcNo=131974&pageNo=1&pageSize=1000",
		"GET /vserver/v2/getAccessControlGroupList"+vsQ+"&vpcNo=131974&pageNo=2&pageSize=1000",
	)
	if len(got) != vserverPageSize+1 {
		t.Fatalf("len %d", len(got))
	}
}

func TestVServerEmptyListIsSlice(t *testing.T) {
	h := newHarness(t, ok(map[string]any{}))

	got, err := h.vserver().ACGs(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("got %#v, want 빈 슬라이스", got)
	}
}

// 없는 번호도 200 + 빈 목록이 온다 — 성공으로 읽으면 빈 ACG 에 규칙을 쓰려 든다.
func TestResolveACGByNumberMissing(t *testing.T) {
	h := newHarness(t, vsList("getAccessControlGroupDetail", "accessControlGroupList"))

	_, err := h.vserver().ResolveACG(t.Context(), "1")
	h.wantTails("GET /vserver/v2/getAccessControlGroupDetail" + vsQ + "&accessControlGroupNo=1")
	wantErr(t, err, "ACG '1' 없음")
}

// 이름은 정확히 일치해야 한다 — API 의 이름 필터는 부분 일치라 쓰지 않는다.
func TestResolveACGByNameIsExact(t *testing.T) {
	h := newHarness(t, vsList("getAccessControlGroupList", "accessControlGroupList", testACG))

	_, err := h.vserver().ResolveACG(t.Context(), "nks")
	wantErr(t, err, "ACG 'nks' 없음")

	h = newHarness(t, vsList("getAccessControlGroupList", "accessControlGroupList", testACG,
		map[string]any{"accessControlGroupNo": "9", "accessControlGroupName": "nks-acg", "vpcNo": "2"}))
	_, err = h.vserver().ResolveACG(t.Context(), "nks-acg")
	wantErr(t, err, "ACG 'nks-acg' 가 2개")
}

// vpcNo 는 Required 다. CIDR 의 '/' 와 설명의 공백·한글은 encodeURIComponent 로 인코딩한다.
func TestChangeACGRuleAddInbound(t *testing.T) {
	h := newHarness(t, ok(map[string]any{}))

	err := h.vserver().ChangeACGRule(t.Context(), testACG, true, true,
		ACGRule{Protocol: "TCP", IPBlock: "10.0.0.0/16", PortRange: "5432", Description: "앱 clients"})
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vserver/v2/addAccessControlGroupInboundRule" + vsQ +
		"&vpcNo=131974&accessControlGroupNo=330562" +
		"&accessControlGroupRuleList.1.protocolTypeCode=TCP" +
		"&accessControlGroupRuleList.1.ipBlock=10.0.0.0%2F16" +
		"&accessControlGroupRuleList.1.portRange=5432" +
		"&accessControlGroupRuleList.1.accessControlGroupRuleDescription=%EC%95%B1%20clients")
}

// 삭제는 설명을 보내지 않는다. port 가 없는 프로토콜은 portRange 도 빠진다.
func TestChangeACGRuleRemoveOutboundBySourceACG(t *testing.T) {
	h := newHarness(t, ok(map[string]any{}))

	err := h.vserver().ChangeACGRule(t.Context(), testACG, false, false,
		ACGRule{Protocol: "ICMP", SourceACG: "410336", Description: "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vserver/v2/removeAccessControlGroupOutboundRule" + vsQ +
		"&vpcNo=131974&accessControlGroupNo=330562" +
		"&accessControlGroupRuleList.1.protocolTypeCode=ICMP" +
		"&accessControlGroupRuleList.1.accessControlGroupSequence=410336")
}

func TestChangeACGRuleRejectsErrorInBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"error": map[string]any{"errorCode": "1007", "message": "duplicate rule"}}))

	err := h.vserver().ChangeACGRule(t.Context(), testACG, true, true, ACGRule{Protocol: "TCP", IPBlock: "0.0.0.0/0", PortRange: "22"})
	wantErr(t, err, "API error — 1007 / duplicate rule")
}

// 서버 객체에는 비공인 IP 가 없다 — NIC 를 instanceNo 로 붙인다. NIC 없는 서버도 null 이 아니라 [] 다.
func TestServersAttachNICs(t *testing.T) {
	h := newHarness(t,
		vsList("getServerInstanceList", "serverInstanceList",
			map[string]any{"serverInstanceNo": "1", "serverName": "a"},
			map[string]any{"serverInstanceNo": "2", "serverName": "b"}),
		vsList("getNetworkInterfaceList", "networkInterfaceList",
			map[string]any{"instanceNo": "1", "ip": "10.0.0.1"},
			map[string]any{"instanceNo": "99", "ip": "10.0.0.99"}))

	got, err := h.vserver().Servers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vserver/v2/getServerInstanceList"+vsQ+"&pageNo=1&pageSize=1000",
		"GET /vserver/v2/getNetworkInterfaceList"+vsQ+"&pageNo=1&pageSize=1000",
	)
	if nics := Objs(got[0], "networkInterfaceList"); len(nics) != 1 || Str(nics[0], "ip") != "10.0.0.1" {
		t.Errorf("server 1 nics %v", got[0]["networkInterfaceList"])
	}
	if nics, ok := got[1]["networkInterfaceList"].([]any); !ok || len(nics) != 0 {
		t.Errorf("server 2 nics %#v", got[1]["networkInterfaceList"])
	}
}

// 상세 조회도 없는 번호는 200 + 빈 목록이다(실측). 서버 객체에 없는 비공인 IP 를 위해 NIC 를 붙인다.
func TestResolveServerByNumber(t *testing.T) {
	h := newHarness(t,
		vsList("getServerInstanceDetail", "serverInstanceList", map[string]any{"serverInstanceNo": "141067723", "serverName": "app-w"}),
		vsList("getNetworkInterfaceList", "networkInterfaceList", map[string]any{"instanceNo": "141067723", "ip": "10.10.1.7"}))

	sv, err := h.vserver().ResolveServer(t.Context(), "141067723")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vserver/v2/getServerInstanceDetail"+vsQ+"&serverInstanceNo=141067723",
		"GET /vserver/v2/getNetworkInterfaceList"+vsQ+"&instanceNo=141067723&pageNo=1&pageSize=1000",
	)
	if nics := Objs(sv, "networkInterfaceList"); len(nics) != 1 || Str(nics[0], "ip") != "10.10.1.7" {
		t.Errorf("nics %v", sv["networkInterfaceList"])
	}

	h = newHarness(t, vsList("getServerInstanceDetail", "serverInstanceList"))
	_, err = h.vserver().ResolveServer(t.Context(), "1")
	wantErr(t, err, "server '1' 없음")
}

func TestResolveNICByNumberMissing(t *testing.T) {
	h := newHarness(t, vsList("getNetworkInterfaceDetail", "networkInterfaceList"))

	_, err := h.vserver().ResolveNIC(t.Context(), "1")
	h.wantTails("GET /vserver/v2/getNetworkInterfaceDetail" + vsQ + "&networkInterfaceNo=1")
	wantErr(t, err, "NIC '1' 없음")
}

// 로그인 키 목록은 pageNo 0 과 1 이 같은 첫 페이지이고 totalRows 가 전체 건수다(실측) — 서버 목록과
// 같은 listAll 로 충분하다.
func TestLoginKeysZonesRegions(t *testing.T) {
	h := newHarness(t,
		vsList("getLoginKeyList", "loginKeyList", map[string]any{"keyName": "deploy-key"}),
		vsList("getZoneList", "zoneList", map[string]any{"zoneCode": "KR-1"}),
		vsList("getRegionList", "regionList", map[string]any{"regionCode": "KR"}))

	keys, err := h.vserver().LoginKeys(t.Context())
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys %v err %v", keys, err)
	}
	if zones, err := h.vserver().Zones(t.Context()); err != nil || len(zones) != 1 {
		t.Fatalf("zones %v err %v", zones, err)
	}
	if regions, err := h.vserver().Regions(t.Context()); err != nil || len(regions) != 1 {
		t.Fatalf("regions %v err %v", regions, err)
	}
	h.wantTails(
		"GET /vserver/v2/getLoginKeyList"+vsQ+"&pageNo=1&pageSize=1000",
		"GET /vserver/v2/getZoneList"+vsQ,
		"GET /vserver/v2/getRegionList"+vsQ,
	)
}

// 이름 ref 가 여럿이어도 서버 목록은 한 번만 받는다. 번호 ref 는 조회 없이 그대로 간다.
func TestResolveServerNosListsOnce(t *testing.T) {
	h := newHarness(t, vsList("getServerInstanceList", "serverInstanceList",
		map[string]any{"serverInstanceNo": "11", "serverName": "app-a"},
		map[string]any{"serverInstanceNo": "22", "serverName": "app-b"}))

	nos, err := h.vserver().ResolveServerNos(t.Context(), []string{"99", "app-a", "app-b"})
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vserver/v2/getServerInstanceList" + vsQ + "&pageNo=1&pageSize=1000")
	if fmt.Sprint(nos) != "[99 11 22]" {
		t.Errorf("nos %v", nos)
	}
}

// start·stop·reboot·반납 보호·이름 변경은 실계정에서 시험하지 않는다 — 요청 형태는 여기서만 고정한다.
func TestServerPowerQuery(t *testing.T) {
	for _, tc := range []struct {
		op     ServerPowerOp
		action string
	}{{ServerStart, "startServerInstances"}, {ServerStop, "stopServerInstances"}, {ServerReboot, "rebootServerInstances"}} {
		h := newHarness(t, vsList(tc.action, "serverInstanceList",
			map[string]any{"serverInstanceNo": "11", "serverInstanceStatusName": "booting"}))

		got, err := h.vserver().Power(t.Context(), tc.op, []string{"11", "22"})
		if err != nil {
			t.Fatal(err)
		}
		h.wantTails("GET /vserver/v2/" + tc.action + vsQ + "&serverInstanceNoList.1=11&serverInstanceNoList.2=22")
		if len(got) != 1 || Str(got[0], "serverInstanceStatusName") != "booting" {
			t.Errorf("%s: %v", tc.action, got)
		}
	}
}

func TestServerPowerRejectsErrorInBody(t *testing.T) {
	h := newHarness(t, rawStub(400, `{"responseError":{"returnCode":"1003","returnMessage":"invalid server status"}}`))

	_, err := h.vserver().Power(t.Context(), ServerStop, []string{"11"})
	wantErr(t, err, "1003 invalid server status")
}

func TestSetProtectTerminationAndRename(t *testing.T) {
	h := newHarness(t, ok(map[string]any{}), ok(map[string]any{}), ok(map[string]any{}))

	if err := h.vserver().SetProtectTermination(t.Context(), "11", false); err != nil {
		t.Fatal(err)
	}
	if err := h.vserver().SetProtectTermination(t.Context(), "11", true); err != nil {
		t.Fatal(err)
	}
	if err := h.vserver().RenameServer(t.Context(), "11", "app-w2"); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vserver/v2/setProtectServerTermination"+vsQ+"&serverInstanceNo=11&isProtectServerTermination=false",
		"GET /vserver/v2/setProtectServerTermination"+vsQ+"&serverInstanceNo=11&isProtectServerTermination=true",
		"GET /vserver/v2/changeServerInstanceName"+vsQ+"&serverInstanceNo=11&serverName=app-w2",
	)
}

// NIC 의 serverName 필터는 부분 일치이고 Cloud DB 인스턴스까지 걸린다 — 이름은 서버 목록에서 고른다.
func TestServerNICsByName(t *testing.T) {
	h := newHarness(t,
		vsList("getServerInstanceList", "serverInstanceList", map[string]any{"serverInstanceNo": "141067723", "serverName": "app-w"}),
		vsList("getNetworkInterfaceList", "networkInterfaceList"))

	no, err := h.vserver().ResolveServerNo(t.Context(), "app-w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.vserver().NICs(t.Context(), no); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vserver/v2/getServerInstanceList"+vsQ+"&pageNo=1&pageSize=1000",
		"GET /vserver/v2/getNetworkInterfaceList"+vsQ+"&instanceNo=141067723&pageNo=1&pageSize=1000",
	)
}
