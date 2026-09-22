package api

import "testing"

// 리전은 host 가 아니라 URI path 세그먼트다. KR 만 무표기(`/vnks/v2`)라 규칙으로 유추할 수
// 없고, 문서의 리전별 URI 표를 그대로 고정한다.
func TestNKSBasePath(t *testing.T) {
	for region, want := range map[string]string{"KR": "/vnks/v2", "SGN": "/vnks/sgn-v2", "JPN": "/vnks/jpn-v2"} {
		got, err := NKSBasePath(region)
		if err != nil || got != want {
			t.Errorf("NKSBasePath(%q) = %q, %v; want %q", region, got, err, want)
		}
	}
}

// 미지원 리전을 lowercase-v2 류의 규칙으로 조립하면 apigw 404 가 되어 원인이 안 보인다.
func TestNKSBasePathRejectsUnsupported(t *testing.T) {
	for _, region := range []string{"USWN", ""} {
		_, err := NKSBasePath(region)
		wantErr(t, err, "NKS 미지원 리전")
	}
	_, err := NKSBasePath("USWN")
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
