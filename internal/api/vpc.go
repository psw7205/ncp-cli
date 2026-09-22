// VPC — NCP 공통 API(`ncloud.apigw.ntruss.com`)에 속한다. VPC 전용 host 가 따로 있지 않다.
// 응답 봉투는 `{action}Response` 래퍼다.
// 공식 스펙: https://api.ncloud-docs.com/docs/networking-vpc

package api

import (
	"context"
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
	ctx, cancel := context.WithTimeout(ctx, vpcTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, "GET", pathWithQuery, nil)
	if err != nil {
		return nil, err
	}
	if err := checkEnvelope(r); err != nil {
		return nil, err
	}
	m, ok := r.JSON.(map[string]any)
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
