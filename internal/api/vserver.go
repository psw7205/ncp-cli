// Server (VPC) — NCP 공통 API(`ncloud.apigw.ntruss.com`)의 `/vserver/v2`. 봉투는 VPC 와 같은
// `{action}Response` 래퍼라 commonGet 을 같이 쓴다. ACG·NIC 도 이 API 에 속한다.
//
// 목록 페이지네이션은 문서와 실물이 다르다(실호출로 확인):
//   - pageNo=0 은 문서상 첫 페이지지만 ACG·NIC 목록은 빈 페이지, 서버 목록은 1 과 같은 페이지다
//   - 서버 목록의 totalRows 는 페이징할 때 전체가 아니라 그 페이지의 건수다
//
// 그래서 1 부터 세고, 종료는 totalRows 가 아니라 짧은 페이지로 판정한다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/compute-vserver

package api

import (
	"context"
	"errors"
	"fmt"
)

const (
	vserverHost     = "https://ncloud.apigw.ntruss.com"
	vserverBase     = "/vserver/v2/"
	vserverPageSize = 1000
)

type VServer struct {
	c      *Client
	host   string
	region string
}

func NewVServer(c *Client, region string) *VServer {
	return &VServer{c: c, host: vserverHost, region: region}
}

// call 은 `{action}Response` 를 준다. query 는 `&` 로 시작하는 추가 파라미터다.
func (s *VServer) call(ctx context.Context, action, query string) (map[string]any, error) {
	q := "?regionCode=" + encodeURIComponent(s.region) + "&responseFormatType=json" + query
	d, err := commonGet(ctx, s.c, s.host, vserverBase+action+q)
	if err != nil {
		return nil, err
	}
	return Obj(d, action+"Response"), nil
}

func (s *VServer) listAll(ctx context.Context, action, listKey, query string) ([]map[string]any, error) {
	out := []map[string]any{}
	for pageNo := 1; ; pageNo++ {
		res, err := s.call(ctx, action, fmt.Sprintf("%s&pageNo=%d&pageSize=%d", query, pageNo, vserverPageSize))
		if err != nil {
			return nil, err
		}
		batch := Objs(res, listKey)
		out = append(out, batch...)
		if len(batch) < vserverPageSize {
			return out, nil
		}
	}
}

func (s *VServer) ACGs(ctx context.Context, vpcNo string) ([]map[string]any, error) {
	q := ""
	if vpcNo != "" {
		q = "&vpcNo=" + encodeURIComponent(vpcNo)
	}
	return s.listAll(ctx, "getAccessControlGroupList", "accessControlGroupList", q)
}

// ResolveACG 는 번호만이 아니라 ACG 객체를 돌려준다 — 규칙 변경 API 가 vpcNo 를 필수로 받는다.
// 이름 필터(accessControlGroupName)는 부분 일치라 쓰지 않고 목록에서 정확히 고른다.
func (s *VServer) ResolveACG(ctx context.Context, ref string) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New("ACG 이름 또는 번호가 필요하다")
	}
	if digitsPattern.MatchString(ref) {
		res, err := s.call(ctx, "getAccessControlGroupDetail", "&accessControlGroupNo="+ref)
		if err != nil {
			return nil, err
		}
		// 없는 번호도 에러가 아니라 200 + 빈 목록이다.
		acgs := Objs(res, "accessControlGroupList")
		if len(acgs) == 0 {
			return nil, fmt.Errorf("ACG '%s' 없음 — 'ncp acg list' 로 확인", ref)
		}
		return acgs[0], nil
	}
	acgs, err := s.ACGs(ctx, "")
	if err != nil {
		return nil, err
	}
	return PickOne(ref, acgs, RefSpec{
		Kind: "ACG", Hint: "'ncp acg list' 로 확인",
		NameKey: "accessControlGroupName", IDKey: "accessControlGroupNo", IDLabel: "ACG 번호",
		Detail: func(m map[string]any) string { return "vpcNo=" + Str(m, "vpcNo") },
	})
}

// ACGRules 는 inbound·outbound 규칙을 함께 준다. 페이지네이션이 없는 API 다.
func (s *VServer) ACGRules(ctx context.Context, acgNo string) ([]map[string]any, error) {
	res, err := s.call(ctx, "getAccessControlGroupRuleList", "&accessControlGroupNo="+encodeURIComponent(acgNo))
	if err != nil {
		return nil, err
	}
	return Objs(res, "accessControlGroupRuleList"), nil
}

// ACGRule 의 대상은 IPBlock 과 SourceACG 중 하나만 채운다 — API 가 동시 지정을 거부한다.
type ACGRule struct {
	Protocol    string
	IPBlock     string
	SourceACG   string
	PortRange   string
	Description string
}

// ChangeACGRule 은 규칙 하나를 추가하거나 지운다. 추가는 기존 규칙에 덧붙이고(교체가 아니다),
// 삭제는 protocol·대상·portRange 가 일치하는 규칙을 지운다 — 설명은 삭제 조건이 아니다.
// inbound 와 outbound 는 파라미터가 아니라 엔드포인트가 다르다.
func (s *VServer) ChangeACGRule(ctx context.Context, acg map[string]any, add, inbound bool, r ACGRule) error {
	action := "removeAccessControlGroup"
	if add {
		action = "addAccessControlGroup"
	}
	if inbound {
		action += "InboundRule"
	} else {
		action += "OutboundRule"
	}

	const p = "&accessControlGroupRuleList.1."
	q := "&vpcNo=" + encodeURIComponent(Str(acg, "vpcNo")) +
		"&accessControlGroupNo=" + encodeURIComponent(Str(acg, "accessControlGroupNo")) +
		p + "protocolTypeCode=" + encodeURIComponent(r.Protocol)
	if r.IPBlock != "" {
		q += p + "ipBlock=" + encodeURIComponent(r.IPBlock)
	} else {
		q += p + "accessControlGroupSequence=" + encodeURIComponent(r.SourceACG)
	}
	if r.PortRange != "" {
		q += p + "portRange=" + encodeURIComponent(r.PortRange)
	}
	if add && r.Description != "" {
		q += p + "accessControlGroupRuleDescription=" + encodeURIComponent(r.Description)
	}
	_, err := s.call(ctx, action, q)
	return err
}

// Servers 는 각 서버에 NIC 목록을 networkInterfaceList 로 붙인다. 서버 객체에는 비공인 IP 가
// 없고 NIC 의 ip 에만 있다.
func (s *VServer) Servers(ctx context.Context) ([]map[string]any, error) {
	servers, err := s.listAll(ctx, "getServerInstanceList", "serverInstanceList", "")
	if err != nil {
		return nil, err
	}
	nics, err := s.NICs(ctx, "")
	if err != nil {
		return nil, err
	}
	byInstance := map[string][]any{}
	for _, n := range nics {
		k := Str(n, "instanceNo")
		byInstance[k] = append(byInstance[k], n)
	}
	for _, sv := range servers {
		list := byInstance[Str(sv, "serverInstanceNo")]
		if list == nil {
			list = []any{}
		}
		sv["networkInterfaceList"] = list
	}
	return servers, nil
}

// NICs 는 instanceNo 가 비면 리전의 NIC 전부다. 서버가 아닌 인스턴스(Cloud DB 등)의 NIC 도 섞여 온다.
func (s *VServer) NICs(ctx context.Context, instanceNo string) ([]map[string]any, error) {
	q := ""
	if instanceNo != "" {
		q = "&instanceNo=" + encodeURIComponent(instanceNo)
	}
	return s.listAll(ctx, "getNetworkInterfaceList", "networkInterfaceList", q)
}

// ResolveServerNo — NIC 목록의 serverName 필터는 부분 일치이고 서버가 아닌 인스턴스까지 걸려서,
// 이름은 서버 목록에서 정확히 고른 뒤 instanceNo 로 거른다.
func (s *VServer) ResolveServerNo(ctx context.Context, ref string) (string, error) {
	if digitsPattern.MatchString(ref) {
		return ref, nil
	}
	servers, err := s.listAll(ctx, "getServerInstanceList", "serverInstanceList", "")
	if err != nil {
		return "", err
	}
	sv, err := PickOne(ref, servers, RefSpec{
		Kind: "server", Hint: "'ncp server list' 로 확인",
		NameKey: "serverName", IDKey: "serverInstanceNo", IDLabel: "serverInstanceNo",
		Detail: func(m map[string]any) string { return "(" + Str(m, "serverInstanceStatus", "code") + ")" },
	})
	if err != nil {
		return "", err
	}
	return Str(sv, "serverInstanceNo"), nil
}
