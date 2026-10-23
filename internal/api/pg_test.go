package api

import "testing"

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
		pgStub("getCloudPostgresqlBackupDetailList", "cloudPostgresqlBackupDetailList", map[string]any{"fileName": "417663"}))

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
	if len(sum) != 1 || len(files) != 1 || Str(files[0], "fileName") != "417663" {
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
