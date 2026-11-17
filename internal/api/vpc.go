// VPC — NCP 공통 API(`ncloud.apigw.ntruss.com`)에 속한다. VPC 전용 host 가 따로 있지 않다.
// 응답 봉투는 `{action}Response` 래퍼다.
// 공식 스펙: https://api.ncloud-docs.com/docs/networking-vpc

package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	vpcHost    = "https://ncloud.apigw.ntruss.com"
	vpcTimeout = 20 * time.Second
)

type VPC struct {
	c    *Client
	host string
}

func NewVPC(c *Client) *VPC { return &VPC{c: c, host: vpcHost} }

func (s *VPC) get(ctx context.Context, pathWithQuery string) (map[string]any, error) {
	return commonGet(ctx, s.c, s.host, pathWithQuery)
}

// commonGet 은 공통 API 조회다. Server(`/vserver/v2`) 도 같은 host·봉투라 이것을 쓴다.
func commonGet(ctx context.Context, c *Client, host, pathWithQuery string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, vpcTimeout)
	defer cancel()

	r, err := c.Request(ctx, host, "GET", pathWithQuery, nil)
	if err != nil {
		return nil, err
	}
	if err := gatewayError(r); err != nil {
		return nil, err
	}
	// 없는 vpcNo 같은 파라미터 오류는 Billing 과 같은 400 + responseError 로 온다(실측, getNetworkAclList).
	m, ok := r.JSON.(map[string]any)
	if e := Obj(m, "responseError"); e != nil {
		return nil, &APIError{Raw: strings.TrimSpace(Str(e, "returnCode") + " " + Str(e, "returnMessage"))}
	}
	if err := httpFailure(r); err != nil {
		return nil, err
	}
	if !ok {
		return nil, &HTTPError{Status: r.Status, Text: r.Text}
	}
	return m, nil
}

// ListWithSubnets 는 VPC 목록과 각 VPC 의 subnet 을 함께 조회한다. subnet 목록 API 가 VPC
// 하위라 순회가 필요하다.
func (s *VPC) ListWithSubnets(ctx context.Context, regionCode string) ([]map[string]any, error) {
	// responseFormatType=json 은 실질 필수다 — 빠지면 XML 이 와서 파싱이 실패한다.
	q := "regionCode=" + encodeURIComponent(regionCode) + "&responseFormatType=json"

	d, err := s.get(ctx, "/vpc/v2/getVpcList?"+q)
	if err != nil {
		return nil, err
	}
	vpcs := Objs(d, "getVpcListResponse", "vpcList")

	out := make([]map[string]any, 0, len(vpcs))
	for _, v := range vpcs {
		res, err := s.get(ctx, "/vpc/v2/getSubnetList?"+q+"&vpcNo="+Str(v, "vpcNo"))
		if err != nil {
			return nil, err
		}
		subnets := At(res, "getSubnetListResponse", "subnetList")
		if subnets == nil {
			subnets = []any{}
		}
		merged := make(map[string]any, len(v)+1)
		for k, val := range v {
			merged[k] = val
		}
		// 사람 출력은 VPC 줄 아래 subnet 을 들여쓰기로 붙이지만, 그 관계가 JSON 에서는 중첩이어야 한다.
		merged["subnetList"] = subnets
		out = append(out, merged)
	}
	return out, nil
}

// list 는 `{action}Response.{key}` 배열을 꺼낸다. 비어도 nil 이 아니라 빈 슬라이스다.
func (s *VPC) list(ctx context.Context, action, key, q string) ([]map[string]any, error) {
	d, err := s.get(ctx, "/vpc/v2/"+action+"?"+q)
	if err != nil {
		return nil, err
	}
	return Objs(d, action+"Response", key), nil
}

// vpcQuery 는 리전 공통 쿼리에 선택적 vpcNo 필터를 붙인다. 목록 API 들은 vpcNo 없이 리전 전체를 준다.
func vpcQuery(regionCode, vpcNo string) string {
	q := "regionCode=" + encodeURIComponent(regionCode) + "&responseFormatType=json"
	if vpcNo != "" {
		q += "&vpcNo=" + encodeURIComponent(vpcNo)
	}
	return q
}

// RouteTables 는 라우트 테이블마다 라우트(routeList)와 연관 subnet(subnetList)을 붙인다.
func (s *VPC) RouteTables(ctx context.Context, regionCode, vpcNo string) ([]map[string]any, error) {
	tables, err := s.list(ctx, "getRouteTableList", "routeTableList", vpcQuery(regionCode, vpcNo))
	if err != nil {
		return nil, err
	}
	for _, t := range tables {
		if err := s.attachRoutes(ctx, regionCode, t); err != nil {
			return nil, err
		}
	}
	return tables, nil
}

func (s *VPC) attachRoutes(ctx context.Context, regionCode string, t map[string]any) error {
	no := "&routeTableNo=" + encodeURIComponent(Str(t, "routeTableNo"))
	// getRouteList 는 vpcNo 가 필수다 — 필터를 받지 않았어도 테이블의 vpcNo 를 넘긴다.
	routes, err := s.list(ctx, "getRouteList", "routeList", vpcQuery(regionCode, Str(t, "vpcNo"))+no)
	if err != nil {
		return err
	}
	subnets, err := s.list(ctx, "getRouteTableSubnetList", "subnetList", vpcQuery(regionCode, "")+no)
	if err != nil {
		return err
	}
	t["routeList"], t["subnetList"] = routes, subnets
	return nil
}

// NetworkACLs 는 NACL 마다 규칙(networkAclRuleList)과 그 NACL 을 쓰는 subnet(subnetList)을 붙인다.
// NACL→subnet 조회 API 가 없어 subnet 목록의 networkAclNo 로 역방향 매핑한다.
func (s *VPC) NetworkACLs(ctx context.Context, regionCode, vpcNo string) ([]map[string]any, error) {
	acls, err := s.list(ctx, "getNetworkAclList", "networkAclList", vpcQuery(regionCode, vpcNo))
	if err != nil || len(acls) == 0 {
		return acls, err
	}
	subnets, err := s.list(ctx, "getSubnetList", "subnetList", vpcQuery(regionCode, vpcNo))
	if err != nil {
		return nil, err
	}
	for _, a := range acls {
		if err := s.attachRules(ctx, regionCode, a, subnets); err != nil {
			return nil, err
		}
	}
	return acls, nil
}

// attachRules 의 subnets 는 NACL 의 VPC 를 덮는 subnet 목록이고, 그중 networkAclNo 가 같은 것만 붙인다.
func (s *VPC) attachRules(ctx context.Context, regionCode string, a map[string]any, subnets []map[string]any) error {
	rules, err := s.list(ctx, "getNetworkAclRuleList", "networkAclRuleList",
		vpcQuery(regionCode, "")+"&networkAclNo="+encodeURIComponent(Str(a, "networkAclNo")))
	if err != nil {
		return err
	}
	used := []map[string]any{}
	for _, sn := range subnets {
		if Str(sn, "networkAclNo") == Str(a, "networkAclNo") {
			used = append(used, sn)
		}
	}
	a["networkAclRuleList"], a["subnetList"] = rules, used
	return nil
}

// NatGateways 는 vpcNo 를 클라이언트에서 거른다. getNatGatewayInstanceList 에는 vpcNo 필터가 없고,
// 넘기면 에러 없이 무시되어 다른 VPC 의 게이트웨이까지 온다(실측).
func (s *VPC) NatGateways(ctx context.Context, regionCode, vpcNo string) ([]map[string]any, error) {
	gws, err := s.list(ctx, "getNatGatewayInstanceList", "natGatewayInstanceList", vpcQuery(regionCode, ""))
	if err != nil || vpcNo == "" {
		return gws, err
	}
	out := []map[string]any{}
	for _, g := range gws {
		if Str(g, "vpcNo") == vpcNo {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *VPC) Peerings(ctx context.Context, regionCode string) ([]map[string]any, error) {
	return s.list(ctx, "getVpcPeeringInstanceList", "vpcPeeringInstanceList", vpcQuery(regionCode, ""))
}

func (s *VPC) DenyAllowGroups(ctx context.Context, regionCode, vpcNo string) ([]map[string]any, error) {
	return s.list(ctx, "getNetworkAclDenyAllowGroupList", "networkAclDenyAllowGroupList", vpcQuery(regionCode, vpcNo))
}

// vpcResource 는 목록·상세 API 쌍이다. 상세 응답도 목록과 같은 {key} 배열로 온다.
type vpcResource struct {
	list, detail, key, noParam string
	need                       string // 빈 ref 의 에러 문장
	ref                        RefSpec
}

func vpcRef(kind, hint, nameKey, idKey string) RefSpec {
	return RefSpec{
		Kind: kind, Hint: hint, NameKey: nameKey, IDKey: idKey, IDLabel: idKey,
		// subnet·라우트 테이블·NACL 이름은 VPC 가 다르면 겹칠 수 있다.
		Detail: func(m map[string]any) string { return "vpcNo=" + Str(m, "vpcNo") },
	}
}

var (
	vpcRes = vpcResource{list: "getVpcList", detail: "getVpcDetail", key: "vpcList", noParam: "vpcNo",
		need: "VPC 이름 또는 vpcNo 가 필요하다",
		ref:  vpcRef("VPC", "'ncp vpc list' 로 확인", "vpcName", "vpcNo")}
	subnetRes = vpcResource{list: "getSubnetList", detail: "getSubnetDetail", key: "subnetList", noParam: "subnetNo",
		need: "subnet 이름 또는 subnetNo 가 필요하다",
		ref:  vpcRef("subnet", "'ncp vpc list' 로 확인", "subnetName", "subnetNo")}
	routeTableRes = vpcResource{list: "getRouteTableList", detail: "getRouteTableDetail", key: "routeTableList", noParam: "routeTableNo",
		need: "라우트 테이블 이름 또는 routeTableNo 가 필요하다",
		ref:  vpcRef("route table", "'ncp vpc routes' 로 확인", "routeTableName", "routeTableNo")}
	networkACLRes = vpcResource{list: "getNetworkAclList", detail: "getNetworkAclDetail", key: "networkAclList", noParam: "networkAclNo",
		need: "NACL 이름 또는 networkAclNo 가 필요하다",
		ref:  vpcRef("NACL", "'ncp vpc nacl' 로 확인", "networkAclName", "networkAclNo")}
	natRes = vpcResource{list: "getNatGatewayInstanceList", detail: "getNatGatewayInstanceDetail", key: "natGatewayInstanceList", noParam: "natGatewayInstanceNo",
		need: "NAT Gateway 이름 또는 natGatewayInstanceNo 가 필요하다",
		ref:  vpcRef("NAT Gateway", "'ncp vpc nat' 로 확인", "natGatewayName", "natGatewayInstanceNo")}
	peeringRes = vpcResource{list: "getVpcPeeringInstanceList", detail: "getVpcPeeringInstanceDetail", key: "vpcPeeringInstanceList", noParam: "vpcPeeringInstanceNo",
		need: "VPC Peering 이름 또는 vpcPeeringInstanceNo 가 필요하다",
		ref:  vpcRef("VPC Peering", "'ncp vpc peering' 로 확인", "vpcPeeringName", "vpcPeeringInstanceNo")}
	denyAllowGroupRes = vpcResource{list: "getNetworkAclDenyAllowGroupList", detail: "getNetworkAclDenyAllowGroupDetail", key: "networkAclDenyAllowGroupList", noParam: "networkAclDenyAllowGroupNo",
		need: "Deny-Allow Group 이름 또는 networkAclDenyAllowGroupNo 가 필요하다",
		ref:  vpcRef("Deny-Allow Group", "'ncp vpc nacl-groups' 로 확인", "networkAclDenyAllowGroupName", "networkAclDenyAllowGroupNo")}
)

func (s *VPC) detailByNo(ctx context.Context, regionCode string, r vpcResource, no string) (map[string]any, error) {
	list, err := s.list(ctx, r.detail, r.key, vpcQuery(regionCode, "")+"&"+r.noParam+"="+encodeURIComponent(no))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%s '%s' 없음 — %s", r.ref.Kind, no, r.ref.Hint)
	}
	return list[0], nil
}

// resolve — 번호는 상세 API 로, 이름은 리전 목록에서 고른다. 목록 원소와 상세가 같은 타입이라
// 이름 경로는 상세를 다시 부르지 않는다.
func (s *VPC) resolve(ctx context.Context, regionCode string, r vpcResource, ref string) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New(r.need)
	}
	if digitsPattern.MatchString(ref) {
		return s.detailByNo(ctx, regionCode, r, ref)
	}
	items, err := s.list(ctx, r.list, r.key, vpcQuery(regionCode, ""))
	if err != nil {
		return nil, err
	}
	return PickOne(ref, items, r.ref)
}

// ResolveVPC 는 subnetList 를 붙여 vpc list 원소와 같은 모양을 준다.
func (s *VPC) ResolveVPC(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	v, err := s.resolve(ctx, regionCode, vpcRes, ref)
	if err != nil {
		return nil, err
	}
	subnets, err := s.list(ctx, "getSubnetList", "subnetList", vpcQuery(regionCode, Str(v, "vpcNo")))
	if err != nil {
		return nil, err
	}
	v["subnetList"] = subnets
	return v, nil
}

func (s *VPC) ResolveSubnet(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	return s.resolve(ctx, regionCode, subnetRes, ref)
}

// ResolveRouteTable 은 vpc routes 원소와 같이 routeList·subnetList 를 붙인다.
func (s *VPC) ResolveRouteTable(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	t, err := s.resolve(ctx, regionCode, routeTableRes, ref)
	if err != nil {
		return nil, err
	}
	if err := s.attachRoutes(ctx, regionCode, t); err != nil {
		return nil, err
	}
	return t, nil
}

// ResolveNetworkACL 은 vpc nacl 원소와 같이 networkAclRuleList·subnetList 를 붙인다.
func (s *VPC) ResolveNetworkACL(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	a, err := s.resolve(ctx, regionCode, networkACLRes, ref)
	if err != nil {
		return nil, err
	}
	subnets, err := s.list(ctx, "getSubnetList", "subnetList", vpcQuery(regionCode, Str(a, "vpcNo")))
	if err != nil {
		return nil, err
	}
	if err := s.attachRules(ctx, regionCode, a, subnets); err != nil {
		return nil, err
	}
	return a, nil
}

func (s *VPC) ResolveNatGateway(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	return s.resolve(ctx, regionCode, natRes, ref)
}

func (s *VPC) ResolvePeering(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	return s.resolve(ctx, regionCode, peeringRes, ref)
}

// ResolveDenyAllowGroup — 문서 응답 예시에서 ipList 는 상세에만 있다. 이름으로 고른 뒤에도 상세를 부른다.
func (s *VPC) ResolveDenyAllowGroup(ctx context.Context, regionCode, ref string) (map[string]any, error) {
	g, err := s.resolve(ctx, regionCode, denyAllowGroupRes, ref)
	if err != nil || digitsPattern.MatchString(ref) {
		return g, err
	}
	return s.detailByNo(ctx, regionCode, denyAllowGroupRes, Str(g, "networkAclDenyAllowGroupNo"))
}
