package api

import (
	"encoding/json"
	"testing"
)

// 리전은 host 가 아니라 URI path 세그먼트다. KR 만 무표기(`/vnks/v2`)라 규칙으로 유추할 수
// 없고, 문서의 리전별 URI 표를 그대로 고정한다.
func TestNKSBasePath(t *testing.T) {
	c, _ := NewClient(publicSite, "a", "b")
	for region, want := range map[string]string{"KR": "/vnks/v2", "SGN": "/vnks/sgn-v2", "JPN": "/vnks/jpn-v2"} {
		got, err := NewNKS(c, region).basePath()
		if err != nil || got != want {
			t.Errorf("basePath(%q) = %q, %v; want %q", region, got, err, want)
		}
	}
}

// 미지원 리전을 lowercase-v2 류의 규칙으로 조립하면 apigw 404 가 되어 원인이 안 보인다.
func TestNKSBasePathRejectsUnsupported(t *testing.T) {
	c, _ := NewClient(publicSite, "a", "b")
	for _, region := range []string{"USWN", ""} {
		_, err := NewNKS(c, region).basePath()
		wantErr(t, err, "NKS 미지원 리전")
	}
	_, err := NewNKS(c, "USWN").basePath()
	wantErr(t, err, "지원: KR, SGN, JPN")
}

func TestLooksLikeUUID(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"0000a20e-e0fb-4dc9-af1b-97fd3f8d0000", true},
		{"0000A20E-E0FB-4DC9-AF1B-97FD3F8D0000", true},
		{"my-cluster", false},
		{"0000a20ee0fb4dc9af1b97fd3f8d0000", false},
		{"89b556d0-1234-4abc-8def-0123456789a", false},
		{"", false},
	} {
		if got := LooksLikeUUID(tc.in); got != tc.want {
			t.Errorf("LooksLikeUUID(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

const testUUID = "0000a20e-e0fb-4dc9-af1b-97fd3f8d0000"

var testCluster = map[string]any{
	"uuid": testUUID, "name": "prod", "status": "RUNNING", "k8sVersion": "1.32.3",
	"nodeCount": 3, "hypervisorCode": "KVM", "zoneCode": "KR-1",
}

func TestNKSListUnwrapsClusters(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"clusters": []any{testCluster}}))

	got, err := h.nks("KR").Clusters(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/v2/clusters")
	if len(got) != 1 || Str(got[0], "name") != "prod" {
		t.Fatalf("got %v", got)
	}
}

func TestNKSRegionInPath(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"clusters": []any{}}))

	if _, err := h.nks("SGN").Clusters(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/sgn-v2/clusters")
}

// 노드풀 조회의 hypervisorCode 기본값이 XEN 이라, KVM 클러스터는 클러스터의 hypervisorCode 를
// 쿼리로 넘기지 않으면 에러가 아니라 빈 목록이 온다.
func TestNKSNodePoolsPassesHypervisorCode(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"clusters": []any{testCluster}}),
		ok(map[string]any{"nodePool": []any{map[string]any{"name": "pool-1", "serverSpecCode": "s2-g3"}}}),
	)

	svc := h.nks("KR")
	cluster, err := svc.ResolveCluster(t.Context(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	pools, err := svc.NodePools(t.Context(), cluster)
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vnks/v2/clusters",
		"GET /vnks/v2/clusters/"+testUUID+"/node-pool?hypervisorCode=KVM",
	)
	if len(pools) != 1 {
		t.Fatalf("got %v", pools)
	}
}

func TestNKSResolveByUUIDSkipsList(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"cluster": testCluster}), ok(map[string]any{"nodes": []any{}}))

	svc := h.nks("KR")
	cluster, err := svc.ResolveCluster(t.Context(), testUUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Nodes(t.Context(), Str(cluster, "uuid")); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vnks/v2/clusters/"+testUUID,
		"GET /vnks/v2/clusters/"+testUUID+"/nodes",
	)
}

// 어느 클러스터를 조회했는지 모르는 채로 성공하는 것이 최악의 결과다.
func TestNKSAmbiguousClusterFails(t *testing.T) {
	other := map[string]any{"uuid": "1111a20e-e0fb-4dc9-af1b-97fd3f8d1111", "name": "prod", "status": "RUNNING"}
	h := newHarness(t, ok(map[string]any{"clusters": []any{testCluster, other}}))

	_, err := h.nks("KR").ResolveCluster(t.Context(), "prod")
	wantErr(t, err, "cluster 'prod' 가 2개 — uuid 로 지정할 것:")
	wantErr(t, err, "\n  "+testUUID+" (RUNNING)")
}

func TestNKSMissingClusterFails(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"clusters": []any{}}))

	_, err := h.nks("KR").ResolveCluster(t.Context(), "nope")
	wantErr(t, err, "cluster 'nope' 없음 — 'ncp nks list' 로 확인")
}

func TestNKSResolveRequiresRef(t *testing.T) {
	h := newHarness(t)
	_, err := h.nks("KR").ResolveCluster(t.Context(), "")
	wantErr(t, err, "cluster name 또는 uuid 가 필요하다")
	if len(h.calls) != 0 {
		t.Errorf("요청 전에 거부해야 한다: %v", h.tails())
	}
}

// 문서의 KR URI 표는 /option/version/option/version 으로 세그먼트가 중복돼 있다(오타).
// 문서를 그대로 옮기는 "수정"이 들어오면 여기서 깨진다.
func TestNKSVersionsPathAndBareArray(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"value": "1.32.3-nks.1", "label": "1.32.3"}}))

	got, err := h.nks("KR").Versions(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/v2/option/version")
	if len(got) != 1 || Str(got[0], "value") != "1.32.3-nks.1" {
		t.Fatalf("got %v", got)
	}
}

func TestNKSVersionsEncodesHypervisorCode(t *testing.T) {
	h := newHarness(t, ok([]any{}))

	if _, err := h.nks("KR").Versions(t.Context(), "KVM&x=1"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/v2/option/version?hypervisorCode=KVM%26x%3D1")
}

func TestNKSKubeconfigRequiresField(t *testing.T) {
	h := newHarness(t, ok(map[string]any{}))

	_, err := h.nks("KR").Kubeconfig(t.Context(), testUUID)
	wantErr(t, err, "응답에 kubeconfig 가 없다")
}

func TestNKSRejectsErrorEnvelope(t *testing.T) {
	h := newHarness(t, ok(map[string]any{
		"error": map[string]any{"errorCode": "200", "message": "Authentication Failed"},
	}))

	_, err := h.nks("KR").Clusters(t.Context())
	wantErr(t, err, "API error — 200 / Authentication Failed")
}

// addon 목록은 page 1-base 다. 누적이 totalCount 에 닿으면 멈춘다.
func TestNKSAddonsPagesUntilTotal(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"addons": []any{map[string]any{"addonName": "a"}}, "totalCount": 2, "page": 1, "size": 50}),
		ok(map[string]any{"addons": []any{map[string]any{"addonName": "b"}}, "totalCount": 2, "page": 2, "size": 50}),
	)

	got, err := h.nks("KR").Addons(t.Context(), testUUID)
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vnks/v2/clusters/"+testUUID+"/addons?page=1&size=50",
		"GET /vnks/v2/clusters/"+testUUID+"/addons?page=2&size=50",
	)
	if len(got) != 2 || Str(got[1], "addonName") != "b" {
		t.Fatalf("got %v", got)
	}
}

// --json 은 빈 목록을 null 이 아니라 [] 로 내야 한다.
func TestNKSAddonsEmptyIsNotNil(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"addons": []any{}, "totalCount": 0, "page": 1, "size": 50}))

	got, err := h.nks("KR").Addons(t.Context(), testUUID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("got %#v", got)
	}
}

func TestNKSAddonEncodesRef(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"addonName": "nks-csi", "status": "running"}))

	got, err := h.nks("KR").Addon(t.Context(), testUUID, "nks csi")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/v2/clusters/" + testUUID + "/addons/nks%20csi")
	if Str(got, "status") != "running" {
		t.Fatalf("got %v", got)
	}
}

// 빈 ref 는 경로를 목록 엔드포인트로 접어 목록 응답을 상세로 읽게 만든다.
func TestNKSDetailRefsRequired(t *testing.T) {
	h := newHarness(t)
	svc := h.nks("KR")
	_, err := svc.Addon(t.Context(), testUUID, "")
	wantErr(t, err, "addon 이름 또는 uuid 가 필요하다")
	_, err = svc.AccessEntry(t.Context(), testUUID, "")
	wantErr(t, err, "access entry uuid 가 필요하다")
	if len(h.calls) != 0 {
		t.Errorf("요청 전에 거부해야 한다: %v", h.tails())
	}
}

func TestNKSAccessEntriesUnwrap(t *testing.T) {
	entry := map[string]any{"uuid": "e1", "entry": "nrn:PUB:IAM::1:SubAccount/x"}
	h := newHarness(t, ok(map[string]any{"accessEntries": []any{entry}}), ok(map[string]any{"accessEntry": entry}))

	svc := h.nks("KR")
	list, err := svc.AccessEntries(t.Context(), testUUID)
	if err != nil {
		t.Fatal(err)
	}
	one, err := svc.AccessEntry(t.Context(), testUUID, "e1")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vnks/v2/clusters/"+testUUID+"/access-entries",
		"GET /vnks/v2/clusters/"+testUUID+"/access-entries/e1",
	)
	if len(list) != 1 || Str(one, "uuid") != "e1" {
		t.Fatalf("list %v, one %v", list, one)
	}
}

// 없는 entryUuid 는 404 가 아니라 200 + 빈 객체로 온다. 빈 상세를 성공으로 내면 안 된다.
func TestNKSAccessEntryEmptyIsNotFound(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"accessEntry": map[string]any{}}))

	_, err := h.nks("KR").AccessEntry(t.Context(), testUUID, "nope")
	wantErr(t, err, "access entry 'nope' 없음")
}

func TestNKSIPACLAndOIDCAreBareObjects(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"defaultAction": "allow", "entries": []any{}}),
		ok(map[string]any{"status": false}),
	)

	svc := h.nks("KR")
	acl, err := svc.IPACL(t.Context(), testUUID)
	if err != nil {
		t.Fatal(err)
	}
	oidc, err := svc.OIDC(t.Context(), testUUID)
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vnks/v2/clusters/"+testUUID+"/ip-acl",
		"GET /vnks/v2/clusters/"+testUUID+"/oidc",
	)
	if Str(acl, "defaultAction") != "allow" || At(oidc, "status") != false {
		t.Fatalf("acl %v, oidc %v", acl, oidc)
	}
}

func TestNKSServerImagesBareArray(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"label": "ubuntu-22.04-nksw", "value": "SW.X|123"}}))

	got, err := h.nks("KR").ServerImages(t.Context(), "KVM")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/v2/option/server-image?hypervisorCode=KVM")
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

// KVM 이미지 코드는 `코드|이미지번호` 다. '|' 앞만 보내면 400 이다.
func TestNKSServerSpecsEncodesSoftwareCode(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"value": "s2-g3", "label": "s2-g3(vCPU 2EA, Memory 8GB)"}}))

	got, err := h.nks("KR").ServerSpecs(t.Context(), "SW.VSVR.OS.LNX64.UBNTU.SVR22.WRKND.G003|123", "KR-1")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vnks/v2/option/server-product-code?softwareCode=SW.VSVR.OS.LNX64.UBNTU.SVR22.WRKND.G003%7C123&zoneCode=KR-1")
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

// 고정 노드 수는 오토스케일을 명시적으로 끈다. nodeCount 만 담은 바디의 의미를 문서가 말하지 않는다.
func TestNKSUpdateNodePoolFixedCount(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"uuid": testUUID, "instanceNo": 11}))

	n := 3
	err := h.nks("KR").UpdateNodePool(t.Context(), testUUID, "11", NodePoolUpdate{NodeCount: &n})
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("PATCH /vnks/v2/clusters/" + testUUID + "/node-pool/11")
	h.wantBody(0, `{"nodeCount":3,"autoscale":{"enabled":false}}`)
}

// 오토스케일은 nodeCount 를 보내지 않는다 — 오래된 값을 같이 보내면 그 값으로 조정될 수 있다.
func TestNKSUpdateNodePoolAutoscale(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"uuid": testUUID, "instanceNo": 11}))

	err := h.nks("KR").UpdateNodePool(t.Context(), testUUID, "11",
		NodePoolUpdate{Autoscale: NodePoolAutoscale{Enabled: true, Max: 5, Min: 1}})
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("PATCH /vnks/v2/clusters/" + testUUID + "/node-pool/11")
	h.wantBody(0, `{"autoscale":{"enabled":true,"max":5,"min":1}}`)
}

func TestNKSUpdateNodePoolRejectsErrorEnvelope(t *testing.T) {
	h := newHarness(t, rawStub(400, `{"error":{"errorCode":"400","message":"Bad Request"}}`))

	n := 3
	err := h.nks("KR").UpdateNodePool(t.Context(), testUUID, "11", NodePoolUpdate{NodeCount: &n})
	wantErr(t, err, "API error — 400 / Bad Request")
}

// 숫자는 instanceNo 로 찾는다 — 이름이 숫자인 노드풀은 instanceNo 로 지정해야 한다.
func TestResolveNodePool(t *testing.T) {
	pools := []map[string]any{
		{"name": "web", "instanceNo": json.Number("11"), "status": "RUN"},
		{"name": "12", "instanceNo": json.Number("13"), "status": "RUN"},
	}
	for _, tc := range []struct{ ref, want string }{{"web", "11"}, {"11", "11"}, {"13", "13"}} {
		p, err := ResolveNodePool(tc.ref, pools)
		if err != nil || Str(p, "instanceNo") != tc.want {
			t.Errorf("ResolveNodePool(%q) = %v, %v; want instanceNo %s", tc.ref, p, err, tc.want)
		}
	}
	_, err := ResolveNodePool("nope", pools)
	wantErr(t, err, "nodePool 'nope' 없음 — 'ncp nks nodepools' 로 확인")
	_, err = ResolveNodePool("", pools)
	wantErr(t, err, "노드풀 이름 또는 instanceNo 가 필요하다")
}
