package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"
)

func logsOK(result any) stub {
	return ok(map[string]any{"code": 0, "message": "요청이 정상적으로 처리되었습니다", "result": result})
}

func TestLogsBasePath(t *testing.T) {
	c, _ := NewClient(publicSite, "a", "b")
	for region, want := range map[string]string{"KR": "/api/kr-v1", "jpn": "/api/jpn-v1", "USWN": "/api/uswn-v1"} {
		if got, err := NewLogs(c, region).basePath(); err != nil || got != want {
			t.Errorf("basePath(%q) = %q, %v; want %q", region, got, err, want)
		}
	}
	_, err := NewLogs(c, "US").basePath()
	wantErr(t, err, "미지원 리전 'US' — 지원: kr, sgn, jpn, uswn, den")
}

// 로그 수가 천 단위 쉼표가 박힌 문자열로 온다.
func TestLogCount(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int64
	}{{"57,136", 57136}, {"2", 2}, {json.Number("7"), 7}, {nil, 0}} {
		if got, err := LogCount(tc.in); err != nil || got != tc.want {
			t.Errorf("LogCount(%v) = %d, %v", tc.in, got, err)
		}
	}
	_, err := LogCount("many")
	wantErr(t, err, "숫자가 아니다")
}

func TestCheckLogsInterval(t *testing.T) {
	for _, good := range []string{"30m", "1h", "1d", "500ms", "10s"} {
		if err := CheckLogsInterval(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	// fixed_interval 은 1w 를 파싱하지 못한다
	for _, bad := range []string{"1w", "h", "1H", ""} {
		wantErr(t, CheckLogsInterval(bad), "30m·1h·1d")
	}
}

// 문서는 "Unix Timestamp" 라고만 적었지만 초로 보내면 에러 없이 0건이다. ms 문자열을 고정한다.
func TestLogsSearchSendsMillisecondStringsAndPages(t *testing.T) {
	item := func(ms int64) map[string]any {
		return map[string]any{"logTime": strconv.FormatInt(ms, 10), "logType": "CDB_PostgreSQL", "servername": "db"}
	}
	h := newHarness(t,
		logsOK(map[string]any{"totalCount": 3, "isPaged": true, "searchResult": []any{item(3), item(2)}}),
		logsOK(map[string]any{"totalCount": 3, "isPaged": false, "searchResult": []any{item(1)}}),
	)

	start := time.UnixMilli(1791350000000)
	q := NewLogSearch(start, start.Add(6*time.Hour), "checkpoint", "cdb_postgresql")
	total, logs, err := h.logs("KR").SearchLatest(t.Context(), q, 100)
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/kr-v1/logs/search", "POST /api/kr-v1/logs/search")
	h.wantBody(0, `{"timestampFrom":"1791350000000","timestampTo":"1791371600000","keyword":"checkpoint",`+
		`"logTypes":"cdb_postgresql","pageNo":1,"pageSize":100}`)
	h.wantBody(1, `{"timestampFrom":"1791350000000","timestampTo":"1791371600000","keyword":"checkpoint",`+
		`"logTypes":"cdb_postgresql","pageNo":2,"pageSize":100}`)
	if total != 3 || len(logs) != 3 {
		t.Errorf("total=%d logs=%d", total, len(logs))
	}
}

func TestLogsSearchStopsAtLimit(t *testing.T) {
	items := make([]any, 100)
	for i := range items {
		items[i] = map[string]any{"logTime": fmt.Sprint(i)}
	}
	h := newHarness(t, logsOK(map[string]any{"totalCount": 574, "isPaged": true, "searchResult": items}))

	total, logs, err := h.logs("KR").SearchLatest(t.Context(), NewLogSearch(time.UnixMilli(0), time.UnixMilli(1), "", ""), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.calls) != 1 || total != 574 || len(logs) != 3 {
		t.Errorf("calls=%d total=%d logs=%d", len(h.calls), total, len(logs))
	}
	// 빈 필터는 바디에서 빠진다
	h.wantBody(0, `{"timestampFrom":"0","timestampTo":"1","pageNo":1,"pageSize":100}`)
}

func TestLogsCountsAndAggregation(t *testing.T) {
	h := newHarness(t,
		logsOK("57,136"),
		logsOK("2"),
		logsOK(map[string]any{"chartData": map[string]any{"CDB_PostgreSQL": 24}}),
	)

	svc := h.logs("KR")
	total, err := svc.TotalCount(t.Context())
	if err != nil || total != 57136 {
		t.Fatalf("total=%d err=%v", total, err)
	}
	if recent, err := svc.RecentCount(t.Context()); err != nil || recent != 2 {
		t.Fatalf("recent=%d err=%v", recent, err)
	}
	chart, err := svc.Aggregation(t.Context(), "log_name")
	if err != nil || Str(chart, "CDB_PostgreSQL") != "24" {
		t.Fatalf("chart=%v err=%v", chart, err)
	}
	h.wantTails(
		"GET /api/kr-v1/logs/count/total",
		"GET /api/kr-v1/logs/count/recent",
		"GET /api/kr-v1/logs/count/aggregation?type=log_name",
	)
}

// code 가 0 이 아닌 봉투는 400 으로도 온다. HTTP 검사를 먼저 하면 원문으로 뭉개진다.
func TestLogsNonZeroCodeBeatsHTTPStatus(t *testing.T) {
	h := newHarness(t, rawStub(400, `{"code":400,"message":"Allowed value of pageNo is 1~100"}`))

	_, err := h.logs("KR").TotalCount(t.Context())
	if err == nil || err.Error() != "API error — 400 Allowed value of pageNo is 1~100" {
		t.Fatalf("err = %v", err)
	}
}

func TestLogsRejectsUnsupportedRegionBeforeRequest(t *testing.T) {
	h := newHarness(t)

	_, err := h.logs("US").TotalCount(t.Context())
	wantErr(t, err, "Cloud Log Analytics 미지원 리전")
	if len(h.calls) != 0 {
		t.Errorf("요청이 나갔다: %v", h.tails())
	}
}

// 서비스를 쓰지 않는 리전은 봉투 없이 201 + 빈 본문이다. 0건이 아니라 에러여야 한다.
func TestLogsEmptyBodyIsRegionError(t *testing.T) {
	h := newHarness(t, rawStub(201, ""))

	_, err := h.logs("SGN").TotalCount(t.Context())
	wantErr(t, err, "리전 SGN 에서 빈 응답을 줬다 (HTTP 201)")
}

// isPaged 는 "다음 페이지 있음" 이 아니다 — 한 페이지에 다 온 목록도 true 다. totalCount 로 멈춘다.
// 빈 목록은 null 로 온다.
func TestLogsServersStopAtTotalCountAndNullIsEmpty(t *testing.T) {
	sv := map[string]any{"serverName": "app-1"}
	h := newHarness(t,
		logsOK(map[string]any{"totalCount": 2, "isPaged": true, "vpcServerInfos": []any{sv, sv}}),
		logsOK(map[string]any{"totalCount": 0, "isPaged": true, "clusters": nil}),
	)

	server, err := LogsServerKindOf("server")
	if err != nil {
		t.Fatal(err)
	}
	servers, err := h.logs("KR").Servers(t.Context(), server)
	if err != nil || len(servers) != 2 {
		t.Fatalf("servers=%v err=%v", servers, err)
	}
	nks, _ := LogsServerKindOf("nks")
	clusters, err := h.logs("KR").Servers(t.Context(), nks)
	if err != nil || clusters == nil || len(clusters) != 0 {
		t.Fatalf("clusters=%#v err=%v", clusters, err)
	}
	h.wantTails("GET /api/kr-v1/vpc/servers?pageNo=1&pageSize=100", "GET /api/kr-v1/vpc/servers/kubernetes?pageNo=1&pageSize=100")

	_, err = LogsServerKindOf("mysql")
	wantErr(t, err, "server|baremetal|nks 중 하나다: 'mysql'")
}

// configKey 는 로그 수집 에이전트 Install Key 다. --json 페이로드에서 빠지고 나머지는 남아야 한다.
func TestWithoutConfigKey(t *testing.T) {
	in := []map[string]any{
		{"serverName": "app-1", "collectingInfo": map[string]any{"configKey": "install-key", "isCollecting": true}},
		{"name": "cluster-1"},
	}

	out := WithoutConfigKey(in)
	if _, has := Obj(out[0], "collectingInfo")["configKey"]; has {
		t.Errorf("configKey 가 남았다: %v", out[0])
	}
	if !Bool(out[0], "collectingInfo", "isCollecting") || Str(out[0], "serverName") != "app-1" || Str(out[1], "name") != "cluster-1" {
		t.Errorf("다른 필드가 사라졌다: %v", out)
	}
	if Str(in[0], "collectingInfo", "configKey") != "install-key" {
		t.Error("입력을 바꿨다")
	}
}

func TestLogsExportPaths(t *testing.T) {
	h := newHarness(t,
		logsOK(map[string]any{"totalCount": 1, "exportConfigInfo": []any{map[string]any{"exportBucket": "b"}}}),
		logsOK(map[string]any{"totalCount": 0, "exporthistoryInfo": []any{}}),
	)

	svc := h.logs("KR")
	if c, err := svc.ExportConfigs(t.Context()); err != nil || len(c) != 1 {
		t.Fatalf("configs=%v err=%v", c, err)
	}
	if hist, err := svc.ExportHistory(t.Context()); err != nil || len(hist) != 0 {
		t.Fatalf("history=%v err=%v", hist, err)
	}
	h.wantTails("GET /api/kr-v1/export/config?pageNo=1&pageSize=100", "GET /api/kr-v1/export/history?pageNo=1&pageSize=100")
}
