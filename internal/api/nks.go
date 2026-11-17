// NKS (Ncloud Kubernetes Service) — signature v2 계열, 래퍼 없는 REST.
// 성공 응답은 대개 리소스 키 하나짜리 객체다({clusters} / {cluster} / {nodePool} / {nodes} /
// {kubeconfig} / {accessEntries} / {accessEntry}). addon 상세·IP ACL·OIDC 는 래퍼 없는 객체,
// k8s 버전·서버 이미지·서버 스펙 조회는 맨몸 배열이 온다.
//
// 리전이 host 가 아니라 **URI path 에 박힌다** — KR `/vnks/v2`, 싱가포르 `/vnks/sgn-v2`,
// 일본 `/vnks/jpn-v2`. host 는 `nks.apigw.ntruss.com` 하나라 엔드포인트 분해가 필요 없고,
// base path 를 pathWithQuery 앞에 붙이면 서명 입력에 자연히 포함된다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/compute-vpckubernetesservice

package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	nksHost    = "https://nks.apigw.ntruss.com"
	nksTimeout = 20 * time.Second
)

// NCP_REGION(regionCode)과 URI 의 리전 세그먼트는 규칙으로 유추할 수 없다 — KR 만 무표기다.
// 미지원 리전은 apigw 404 로 죽기 전에 여기서 걸러 어느 축이 틀렸는지 보이게 한다.
var nksRegionBase = map[string]string{"KR": "/vnks/v2", "SGN": "/vnks/sgn-v2", "JPN": "/vnks/jpn-v2"}

// 지원 목록을 에러 문장에 찍을 때의 순서를 고정한다 — map 순회는 무작위다.
var nksRegions = []string{"KR", "SGN", "JPN"}

func NKSBasePath(region string) (string, error) {
	if base, ok := nksRegionBase[region]; ok {
		return base, nil
	}
	return "", fmt.Errorf("NKS 미지원 리전 '%s' — 지원: %s", region, strings.Join(nksRegions, ", "))
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func LooksLikeUUID(s string) bool { return uuidPattern.MatchString(s) }

type NKS struct {
	c      *Client
	host   string
	region string
}

func NewNKS(c *Client, region string) *NKS { return &NKS{c: c, host: nksHost, region: region} }

func (s *NKS) call(ctx context.Context, path string) (any, error) {
	return s.send(ctx, "GET", path, nil)
}

func (s *NKS) send(ctx context.Context, method, path string, body any) (any, error) {
	base, err := NKSBasePath(s.region)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, nksTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, method, base+path, body)
	if err != nil {
		return nil, err
	}
	if err := checkEnvelope(r); err != nil {
		return nil, err
	}
	return r.JSON, nil
}

func (s *NKS) callObj(ctx context.Context, path string) (map[string]any, error) {
	v, err := s.call(ctx, path)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("응답이 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

func (s *NKS) Clusters(ctx context.Context) ([]map[string]any, error) {
	d, err := s.callObj(ctx, "/clusters")
	if err != nil {
		return nil, err
	}
	return Objs(d, "clusters"), nil
}

func (s *NKS) Cluster(ctx context.Context, uuid string) (map[string]any, error) {
	d, err := s.callObj(ctx, "/clusters/"+uuid)
	if err != nil {
		return nil, err
	}
	return Obj(d, "cluster"), nil
}

// ResolveCluster 는 uuid 만이 아니라 cluster 객체를 돌려준다. 노드풀 조회의 hypervisorCode
// 기본값이 XEN 이라, KVM 클러스터는 클러스터의 hypervisorCode 를 같이 넘겨야 빈 목록이
// 되지 않는다.
func (s *NKS) ResolveCluster(ctx context.Context, ref string) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New("cluster name 또는 uuid 가 필요하다")
	}
	if LooksLikeUUID(ref) {
		return s.Cluster(ctx, ref)
	}
	clusters, err := s.Clusters(ctx)
	if err != nil {
		return nil, err
	}
	return PickOne(ref, clusters, RefSpec{
		Kind: "cluster", Hint: "'ncp nks list' 로 확인",
		NameKey: "name", IDKey: "uuid", IDLabel: "uuid",
		Detail: func(m map[string]any) string { return "(" + Str(m, "status") + ")" },
	})
}

func (s *NKS) NodePools(ctx context.Context, cluster map[string]any) ([]map[string]any, error) {
	q := ""
	if h := Str(cluster, "hypervisorCode"); h != "" {
		q = "?hypervisorCode=" + h
	}
	d, err := s.callObj(ctx, "/clusters/"+Str(cluster, "uuid")+"/node-pool"+q)
	if err != nil {
		return nil, err
	}
	return Objs(d, "nodePool"), nil
}

func (s *NKS) Nodes(ctx context.Context, uuid string) ([]map[string]any, error) {
	d, err := s.callObj(ctx, "/clusters/"+uuid+"/nodes")
	if err != nil {
		return nil, err
	}
	return Objs(d, "nodes"), nil
}

func (s *NKS) Kubeconfig(ctx context.Context, uuid string) (string, error) {
	d, err := s.callObj(ctx, "/clusters/"+uuid+"/kubeconfig")
	if err != nil {
		return "", err
	}
	kc := Str(d, "kubeconfig")
	if kc == "" {
		return "", errors.New("응답에 kubeconfig 가 없다")
	}
	return kc, nil
}

func (s *NKS) Versions(ctx context.Context, hypervisorCode string) ([]map[string]any, error) {
	q := ""
	if hypervisorCode != "" {
		q = "?hypervisorCode=" + encodeURIComponent(hypervisorCode)
	}
	// 문서의 KR URI 표는 `/option/version/option/version` 으로 세그먼트가 중복돼 있다(오타).
	// curl 예시와 타 리전 표의 `/option/version` 이 맞고, 실호출로 확인했다.
	v, err := s.call(ctx, "/option/version"+q)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

// addon 목록은 page 가 1-base 다. page=0 을 보내도 에러 없이 page 1 로 바뀌어 온다(실측).
const nksAddonPageSize = 50

func (s *NKS) Addons(ctx context.Context, uuid string) ([]map[string]any, error) {
	all := []map[string]any{}
	for page := 1; ; page++ {
		d, err := s.callObj(ctx, fmt.Sprintf("/clusters/%s/addons?page=%d&size=%d", uuid, page, nksAddonPageSize))
		if err != nil {
			return nil, err
		}
		items := Objs(d, "addons")
		all = append(all, items...)
		if len(items) == 0 || float64(len(all)) >= Num(d, "totalCount") {
			return all, nil
		}
	}
}

// ref 가 비면 경로가 목록 엔드포인트로 접혀 다른 응답을 상세로 읽게 된다.
func (s *NKS) Addon(ctx context.Context, uuid, ref string) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New("addon 이름 또는 uuid 가 필요하다")
	}
	return s.callObj(ctx, "/clusters/"+uuid+"/addons/"+encodeURIComponent(ref))
}

func (s *NKS) AccessEntries(ctx context.Context, uuid string) ([]map[string]any, error) {
	d, err := s.callObj(ctx, "/clusters/"+uuid+"/access-entries")
	if err != nil {
		return nil, err
	}
	return Objs(d, "accessEntries"), nil
}

// 없는 entryUuid 는 404 가 아니라 200 + `{"accessEntry":{}}` 다(실측).
func (s *NKS) AccessEntry(ctx context.Context, uuid, entryUUID string) (map[string]any, error) {
	if entryUUID == "" {
		return nil, errors.New("access entry uuid 가 필요하다")
	}
	d, err := s.callObj(ctx, "/clusters/"+uuid+"/access-entries/"+encodeURIComponent(entryUUID))
	if err != nil {
		return nil, err
	}
	e := Obj(d, "accessEntry")
	if len(e) == 0 {
		return nil, fmt.Errorf("access entry '%s' 없음 — 'ncp nks access-entries' 로 확인", entryUUID)
	}
	return e, nil
}

func (s *NKS) IPACL(ctx context.Context, uuid string) (map[string]any, error) {
	return s.callObj(ctx, "/clusters/"+uuid+"/ip-acl")
}

func (s *NKS) OIDC(ctx context.Context, uuid string) (map[string]any, error) {
	return s.callObj(ctx, "/clusters/"+uuid+"/oidc")
}

func (s *NKS) ServerImages(ctx context.Context, hypervisorCode string) ([]map[string]any, error) {
	q := ""
	if hypervisorCode != "" {
		q = "?hypervisorCode=" + encodeURIComponent(hypervisorCode)
	}
	v, err := s.call(ctx, "/option/server-image"+q)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

// softwareCode 는 서버 이미지 조회의 value 를 그대로 받는다. KVM 은 `코드|이미지번호` 형태이고
// `|` 앞만 보내면 400 이다. 존재하지 않는 코드는 에러가 아니라 200 + [] 다(실측).
func (s *NKS) ServerSpecs(ctx context.Context, softwareCode, zoneCode string) ([]map[string]any, error) {
	v, err := s.call(ctx, "/option/server-product-code?softwareCode="+encodeURIComponent(softwareCode)+
		"&zoneCode="+encodeURIComponent(zoneCode))
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

// NodePoolUpdate 는 updatenodepool 바디다. autoscale 은 항상 보낸다 — nodeCount 만 담은 바디가
// 오토스케일 중인 노드풀에 무엇을 하는지 문서가 말하지 않으므로 그 형태를 만들지 않는다.
// 고정 노드 수는 `{nodeCount, autoscale:{enabled:false}}`, 오토스케일은 nodeCount 없이
// `{autoscale:{enabled:true,max,min}}` 이다 — 오래된 nodeCount 를 같이 보내면 그 값으로 조정될 수 있다.
type NodePoolUpdate struct {
	NodeCount *int              `json:"nodeCount,omitempty"`
	Autoscale NodePoolAutoscale `json:"autoscale"`
}

type NodePoolAutoscale struct {
	Enabled bool `json:"enabled"`
	Max     int  `json:"max,omitempty"`
	Min     int  `json:"min,omitempty"`
}

func (s *NKS) UpdateNodePool(ctx context.Context, uuid, instanceNo string, u NodePoolUpdate) error {
	_, err := s.send(ctx, "PATCH", "/clusters/"+uuid+"/node-pool/"+instanceNo, u)
	return err
}

// ResolveNodePool 은 숫자면 instanceNo, 아니면 이름으로 찾는다.
func ResolveNodePool(ref string, pools []map[string]any) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New("노드풀 이름 또는 instanceNo 가 필요하다")
	}
	key := "name"
	if strings.Trim(ref, "0123456789") == "" {
		key = "instanceNo"
	}
	return PickOne(ref, pools, RefSpec{
		Kind: "nodePool", Hint: "'ncp nks nodepools' 로 확인",
		NameKey: key, IDKey: "instanceNo", IDLabel: "instanceNo",
		Detail: func(m map[string]any) string { return "(" + Str(m, "status") + ")" },
	})
}
