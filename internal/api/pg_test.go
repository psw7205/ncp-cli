package api

import (
	"strings"
	"testing"
)

const pgQuery = "?regionCode=KR&responseFormatType=json"

var testPGSummary = map[string]any{
	"cloudPostgresqlInstanceNo": "100", "cloudPostgresqlServiceName": "prod-pg",
	"cloudPostgresqlInstanceStatusName": "running",
}

// 상세 조회에만 오는 필드(engineVersion 등)를 하나 넣어 목록 원소와 구분한다.
var testPGDetail = map[string]any{
	"cloudPostgresqlInstanceNo": "100", "cloudPostgresqlServiceName": "prod-pg",
	"cloudPostgresqlInstanceStatusName": "running", "engineVersion": "PostgreSQL 17.11",
}

func pgStub(action, key string, items ...map[string]any) stub {
	return ok(map[string]any{action + "Response": map[string]any{"totalRows": len(items), key: items}})
}

func pgListStub(items ...map[string]any) stub {
	return pgStub("getCloudPostgresqlInstanceList", "cloudPostgresqlInstanceList", items...)
}

func pgDetailStub(items ...map[string]any) stub {
	return pgStub("getCloudPostgresqlInstanceDetail", "cloudPostgresqlInstanceList", items...)
}

func TestPGInstances(t *testing.T) {
	h := newHarness(t, pgListStub(testPGSummary))

	got, err := h.pg("KR").Instances(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/getCloudPostgresqlInstanceList" + pgQuery)
	if len(got) != 1 || Str(got[0], "cloudPostgresqlInstanceNo") != "100" {
		t.Fatalf("got %v", got)
	}
}

// 목록 원소는 엔진 버전·도메인·백업 설정이 빠진 요약이다. 이름으로 찾아도 상세를 돌려줘야
// 이름과 번호의 결과가 같다.
func TestPGResolveByNameFetchesDetail(t *testing.T) {
	h := newHarness(t, pgListStub(testPGSummary), pgDetailStub(testPGDetail))

	got, err := h.pg("KR").ResolveInstance(t.Context(), "prod-pg")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpostgresql/v2/getCloudPostgresqlInstanceList"+pgQuery,
		"GET /vpostgresql/v2/getCloudPostgresqlInstanceDetail"+pgQuery+"&cloudPostgresqlInstanceNo=100",
	)
	if Str(got, "engineVersion") != "PostgreSQL 17.11" {
		t.Fatalf("got %v", got)
	}
}

func TestPGResolveByNumberSkipsList(t *testing.T) {
	h := newHarness(t, pgDetailStub(testPGDetail),
		pgStub("getCloudPostgresqlUserList", "cloudPostgresqlUserList",
			map[string]any{"userName": "app", "clientCidr": "10.0.0.0/16", "isReplicationRole": false}))

	svc := h.pg("KR")
	inst, err := svc.ResolveInstance(t.Context(), "100")
	if err != nil {
		t.Fatal(err)
	}
	users, err := svc.Users(t.Context(), Str(inst, "cloudPostgresqlInstanceNo"))
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpostgresql/v2/getCloudPostgresqlInstanceDetail"+pgQuery+"&cloudPostgresqlInstanceNo=100",
		"GET /vpostgresql/v2/getCloudPostgresqlUserList"+pgQuery+"&cloudPostgresqlInstanceNo=100",
	)
	if len(users) != 1 || Str(users[0], "userName") != "app" {
		t.Fatalf("users %v", users)
	}
}

// 어느 인스턴스를 지웠는지 모르는 채로 rm 이 성공하는 것이 최악의 결과다.
func TestPGAmbiguousNameFails(t *testing.T) {
	other := map[string]any{"cloudPostgresqlInstanceNo": "200", "cloudPostgresqlServiceName": "prod-pg",
		"cloudPostgresqlInstanceStatusName": "stopped"}
	h := newHarness(t, pgListStub(testPGSummary, other))

	_, err := h.pg("KR").ResolveInstance(t.Context(), "prod-pg")
	wantErr(t, err, "instance 'prod-pg' 가 2개 — instanceNo 로 지정할 것:")
	wantErr(t, err, "\n  200 (stopped)")
}

func TestPGResolveRequiresRef(t *testing.T) {
	h := newHarness(t)
	_, err := h.pg("KR").ResolveInstance(t.Context(), "")
	wantErr(t, err, "instance name 또는 instanceNo 가 필요하다")
	if len(h.calls) != 0 {
		t.Errorf("요청 전에 거부해야 한다: %v", h.tails())
	}
}

// 실패는 400 + responseError 다. HTTP 검사를 먼저 하면 'HTTP 400 — <원문>' 으로 뭉개진다.
func TestPGPrefersResponseErrorOver400(t *testing.T) {
	h := newHarness(t, rawStub(400,
		`{"responseError":{"returnCode":"5001017","returnMessage":"Unable to lookup cluster instance information."}}`))

	_, err := h.pg("KR").Instance(t.Context(), "1")
	wantErr(t, err, "API error — 5001017 Unable to lookup cluster instance information.")
}

func TestPGRejectsGatewayError(t *testing.T) {
	h := newHarness(t, rawStub(401, `{"error":{"errorCode":"200","message":"Authentication Failed"}}`))

	_, err := h.pg("KR").Instances(t.Context())
	wantErr(t, err, "API error — 200 / Authentication Failed")
}

func TestPGBackupsAndFiles(t *testing.T) {
	h := newHarness(t,
		pgStub("getCloudPostgresqlBackupList", "cloudPostgresqlBackupList", map[string]any{"cloudPostgresqlInstanceNo": "100"}),
		pgStub("getCloudPostgresqlBackupDetailList", "cloudPostgresqlBackupDetailList", map[string]any{"fileName": "100100"}))

	svc := h.pg("KR")
	sum, err := svc.Backups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	files, err := svc.BackupFiles(t.Context(), "100")
	if err != nil {
		t.Fatal(err)
	}
	// getCloudPostgresqlBackupList 는 인스턴스 번호를 받지 않는다.
	h.wantTails(
		"GET /vpostgresql/v2/getCloudPostgresqlBackupList"+pgQuery,
		"GET /vpostgresql/v2/getCloudPostgresqlBackupDetailList"+pgQuery+"&cloudPostgresqlInstanceNo=100",
	)
	if len(sum) != 1 || len(files) != 1 || Str(files[0], "fileName") != "100100" {
		t.Fatalf("sum %v files %v", sum, files)
	}
}

func TestPGProductsEncodesImageCode(t *testing.T) {
	h := newHarness(t, pgStub("getCloudPostgresqlProductList", "productList"))

	if _, err := h.pg("KR").Products(t.Context(), "SW.A&B"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/getCloudPostgresqlProductList" + pgQuery + "&cloudPostgresqlImageProductCode=SW.A%26B")
}

func TestPGDelete(t *testing.T) {
	h := newHarness(t, pgStub("deleteCloudPostgresqlInstance", "cloudPostgresqlInstanceList", testPGDetail))

	if err := h.pg("KR").Delete(t.Context(), "100"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/deleteCloudPostgresqlInstance" + pgQuery + "&cloudPostgresqlInstanceNo=100")
}

var testPGHA = map[string]any{
	"cloudPostgresqlInstanceNo": "100", "cloudPostgresqlServiceName": "prod-pg",
	"cloudPostgresqlServerInstanceList": []any{
		map[string]any{"cloudPostgresqlServerInstanceNo": "102", "cloudPostgresqlServerName": "prod-pg-002",
			"cloudPostgresqlServerRole": map[string]any{"code": "H", "codeName": "Secondary"}},
		map[string]any{"cloudPostgresqlServerInstanceNo": "101", "cloudPostgresqlServerName": "prod-pg-001",
			"cloudPostgresqlServerRole": map[string]any{"code": "M", "codeName": "Primary"}},
	},
}

func TestPGPickServer(t *testing.T) {
	for _, tc := range []struct{ ref, want string }{{"", "101"}, {"prod-pg-002", "102"}, {"102", "102"}} {
		sv, err := PickServer(testPGHA, tc.ref)
		if err != nil {
			t.Fatal(err)
		}
		if got := Str(sv, "cloudPostgresqlServerInstanceNo"); got != tc.want {
			t.Errorf("ref %q: got %s, want %s", tc.ref, got, tc.want)
		}
	}
	_, err := PickServer(testPGHA, "nope")
	wantErr(t, err, "server 'nope' 없음 — 'ncp pg get prod-pg' 로 확인")
}

func TestPGServerLogs(t *testing.T) {
	h := newHarness(t, pgStub("getDbServerLogList", "cloudPostgresqlDbServerLogList",
		map[string]any{"fileName": "postgresql-2026-11-17_000000.log", "fileSize": 82217}))

	got, err := h.pg("KR").ServerLogs(t.Context(), "101")
	if err != nil {
		t.Fatal(err)
	}
	// pageNo 를 주지 않아야 전량이 온다 — 주면 0-base 페이지 하나만 온다.
	h.wantTails("GET /vpostgresql/v2/getDbServerLogList" + pgQuery + "&logType=POSTGRESQL_LOG&cloudPostgresqlServerInstanceNo=101")
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

// 없는 vpcNo 는 에러 없이 빈 subnet 목록이 된다 — 대상 VPC 목록으로 먼저 확인해 거부한다.
func TestPGResolveTargetVPCRejectsUnknown(t *testing.T) {
	vpcs := pgStub("getCloudPostgresqlTargetVpcList", "targetVpcList",
		map[string]any{"vpcNo": "200", "vpcName": "main", "ipv4Cidr": "10.0.0.0/16"})
	h := newHarness(t, vpcs, vpcs, pgStub("getCloudPostgresqlTargetSubnetList", "targetSubnetList"))

	svc := h.pg("KR")
	_, err := svc.ResolveTargetVPC(t.Context(), "1")
	wantErr(t, err, "vpc '1' 없음 — 'ncp pg vpcs' 로 확인")

	vpc, err := svc.ResolveTargetVPC(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TargetSubnets(t.Context(), Str(vpc, "vpcNo"), "SW.VPGSL.G003"); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpostgresql/v2/getCloudPostgresqlTargetVpcList"+pgQuery,
		"GET /vpostgresql/v2/getCloudPostgresqlTargetVpcList"+pgQuery,
		"GET /vpostgresql/v2/getCloudPostgresqlTargetSubnetList"+pgQuery+"&vpcNo=200&cloudPostgresqlImageProductCode=SW.VPGSL.G003",
	)
}

func TestPGBuckets(t *testing.T) {
	h := newHarness(t, pgStub("getCloudPostgresqlBucketList", "cloudPostgresqlBucketList", map[string]any{"bucketName": "db-backup"}))

	got, err := h.pg("KR").Buckets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/getCloudPostgresqlBucketList" + pgQuery)
	if len(got) != 1 || Str(got[0], "bucketName") != "db-backup" {
		t.Fatalf("got %v", got)
	}
}

func TestPGDatabaseAndUserListMutations(t *testing.T) {
	h := newHarness(t,
		pgStub("addCloudPostgresqlDatabaseList", "x"),
		pgStub("deleteCloudPostgresqlDatabaseList", "x"),
		pgStub("deleteCloudPostgresqlUserList", "x"))

	svc := h.pg("KR")
	if err := svc.AddDatabases(t.Context(), "100", "app", []string{"orders", "audit"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDatabases(t.Context(), "100", []string{"orders"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteUsers(t.Context(), "100", []string{"app_ro", "app_rw"}); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /vpostgresql/v2/addCloudPostgresqlDatabaseList"+pgQuery+"&cloudPostgresqlInstanceNo=100"+
			"&cloudPostgresqlDatabaseList.1.name=orders&cloudPostgresqlDatabaseList.1.owner=app"+
			"&cloudPostgresqlDatabaseList.2.name=audit&cloudPostgresqlDatabaseList.2.owner=app",
		"GET /vpostgresql/v2/deleteCloudPostgresqlDatabaseList"+pgQuery+"&cloudPostgresqlInstanceNo=100&cloudPostgresqlDatabaseList.1.name=orders",
		"GET /vpostgresql/v2/deleteCloudPostgresqlUserList"+pgQuery+"&cloudPostgresqlInstanceNo=100"+
			"&cloudPostgresqlUserList.1.name=app_ro&cloudPostgresqlUserList.2.name=app_rw",
	)
}

// '#' 를 인코딩하지 않으면 쿼리가 거기서 잘리고, '=' '%' '?' 는 파라미터 경계를 흐린다.
func TestPGAddUserEncodesPassword(t *testing.T) {
	h := newHarness(t, pgStub("addCloudPostgresqlUserList", "x"))
	off := false

	err := h.pg("KR").AddUser(t.Context(), "100", PGUser{Name: "app_rw", ClientCIDR: "10.0.0.0/16", Password: "Ab1#%=?x", Replication: &off})
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/addCloudPostgresqlUserList" + pgQuery + "&cloudPostgresqlInstanceNo=100" +
		"&cloudPostgresqlUserList.1.name=app_rw&cloudPostgresqlUserList.1.clientCidr=10.0.0.0%2F16" +
		"&cloudPostgresqlUserList.1.password=Ab1%23%25%3D%3Fx&cloudPostgresqlUserList.1.isReplicationRole=false")
}

// 변경은 준 항목만 보낸다. isReplicationRole=false 가 기본으로 실리면 권한이 조용히 회수된다.
func TestPGChangeUserSendsOnlyGivenFields(t *testing.T) {
	h := newHarness(t, pgStub("changeCloudPostgresqlUserList", "x"))

	if err := h.pg("KR").ChangeUser(t.Context(), "100", PGUser{Name: "app_rw", ClientCIDR: "10.1.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/changeCloudPostgresqlUserList" + pgQuery +
		"&cloudPostgresqlInstanceNo=100&cloudPostgresqlUserList.1.name=app_rw&cloudPostgresqlUserList.1.clientCidr=10.1.0.0%2F16")
}

// 전송 실패의 *url.Error 는 요청 URL(비밀번호가 든 쿼리)을 통째로 문장에 싣는다.
func TestPGUserPasswordNeverInTransportError(t *testing.T) {
	h := newHarness(t)
	h.srv.Close()
	pw := "Ab1#%=?x"

	err := h.pg("KR").AddUser(t.Context(), "100", PGUser{Name: "app_rw", ClientCIDR: "10.0.0.0/16", Password: pw})
	wantErr(t, err, "cloudPostgresqlUserList.1.password=****")
	for _, leak := range []string{pw, encodeURIComponent(pw)} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("에러에 비밀번호가 남았다 (%q): %s", leak, err)
		}
	}
}

func TestPGUserPasswordNeverInAPIError(t *testing.T) {
	pw := "Ab1!xyz9"
	h := newHarness(t, rawStub(400,
		`{"responseError":{"returnCode":"5001000","returnMessage":"invalid password `+pw+`"}}`))

	err := h.pg("KR").ChangeUser(t.Context(), "100", PGUser{Name: "app_rw", Password: pw})
	wantErr(t, err, "API error — 5001000 invalid password ****")
	if strings.Contains(err.Error(), pw) {
		t.Errorf("에러에 비밀번호가 남았다: %s", err)
	}
}

func TestPGReboot(t *testing.T) {
	h := newHarness(t, pgStub("rebootCloudPostgresqlServerInstance", "cloudPostgresqlInstanceList", testPGDetail))

	if err := h.pg("KR").Reboot(t.Context(), "101"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /vpostgresql/v2/rebootCloudPostgresqlServerInstance" + pgQuery + "&cloudPostgresqlServerInstanceNo=101")
}
