// VPC — NCP 공통 API(`ncloud.apigw.ntruss.com`)에 속한다. VPC 전용 host 가 따로 있지 않다.
// 응답 봉투는 `{action}Response` 래퍼다.
// 공식 스펙: https://api.ncloud-docs.com/docs/networking-vpc

package api

import (
	"context"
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
		no := "&routeTableNo=" + encodeURIComponent(Str(t, "routeTableNo"))
		// getRouteList 는 vpcNo 가 필수다 — 필터를 받지 않았어도 테이블의 vpcNo 를 넘긴다.
		routes, err := s.list(ctx, "getRouteList", "routeList", vpcQuery(regionCode, Str(t, "vpcNo"))+no)
		if err != nil {
			return nil, err
		}
		subnets, err := s.list(ctx, "getRouteTableSubnetList", "subnetList", vpcQuery(regionCode, "")+no)
		if err != nil {
			return nil, err
		}
		t["routeList"], t["subnetList"] = routes, subnets
	}
	return tables, nil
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
		rules, err := s.list(ctx, "getNetworkAclRuleList", "networkAclRuleList",
			vpcQuery(regionCode, "")+"&networkAclNo="+encodeURIComponent(Str(a, "networkAclNo")))
		if err != nil {
			return nil, err
		}
		used := []map[string]any{}
		for _, sn := range subnets {
			if Str(sn, "networkAclNo") == Str(a, "networkAclNo") {
				used = append(used, sn)
			}
		}
		a["networkAclRuleList"], a["subnetList"] = rules, used
	}
	return acls, nil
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
