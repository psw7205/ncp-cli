package api

import (
	"testing"
	"time"
)

var insightNow = time.Date(2026, 10, 7, 8, 0, 0, 0, time.UTC)

// span 은 ageAgo 전에 시작해 length 동안인 구간이다.
func span(length, ageAgo time.Duration) (time.Time, time.Time) {
	start := insightNow.Add(-ageAgo)
	return start, start.Add(length)
}

// 가이드의 권장 조회 기간·보관 기간 표. 보관 기간을 넘기면 서버는 에러 없이 빈 배열을 준다.
func TestPickIntervalAuto(t *testing.T) {
	for _, tc := range []struct {
		length, age time.Duration
		want        string
	}{
		{time.Hour, time.Hour, "Min1"},
		{6 * time.Hour, 6 * time.Hour, "Min5"},
		{24 * time.Hour, 24 * time.Hour, "Min30"},
		{30 * Day, 30 * Day, "Day1"},
		// 짧은 구간이어도 오래전이면 촘촘한 주기는 이미 지워졌다
		{time.Hour, 10 * Day, "Min5"},
		{time.Hour, 100 * Day, "Hour2"},
	} {
		start, end := span(tc.length, tc.age)
		got, err := PickInterval(start, end, "", insightNow)
		if err != nil || got != tc.want {
			t.Errorf("length %v age %v: %s, %v; want %s", tc.length, tc.age, got, err, tc.want)
		}
	}
	start, end := span(time.Hour, 400*Day)
	_, err := PickInterval(start, end, "", insightNow)
	wantErr(t, err, "365일")
}

func TestPickIntervalExplicit(t *testing.T) {
	start, end := span(30*Day, 30*Day)
	if got, err := PickInterval(start, end, "min5", insightNow); err != nil || got != "Min5" {
		t.Errorf("min5: %s, %v", got, err)
	}
	_, err := PickInterval(start, end, "Min1", insightNow)
	wantErr(t, err, "8일만 보관")
	_, err = PickInterval(start, end, "Min2", insightNow)
	wantErr(t, err, "Min1|Min5|Min30|Hour2|Day1")
}

var (
	testProducts = ok([]any{
		map[string]any{"cw_key": "460438474722512896", "prodName": "Server(VPC)"},
		map[string]any{"cw_key": "680818728480411648", "prodName": "Cloud DB for PostgreSQL(VPC)"},
		map[string]any{"cw_key": "460438727509020672", "prodName": "Load Balancer Monitor(VPC)"},
		map[string]any{"cw_key": "514421184167809024", "prodName": "Load Balancer Target Group(VPC)"},
	})
	allAgg     = []any{"SUM", "COUNT", "MAX", "AVG", "MIN"}
	testSchema = map[string]any{
		"cw_key": "460438474722512896", "prodName": "System/Server(VPC)",
		"fields": []any{
			map[string]any{"name": "instanceNo", "dimension": true, "idDimension": true, "metric": false, "dataType": "STRING"},
			map[string]any{"name": "type", "dimension": true, "metric": false, "dataType": "STRING"},
			map[string]any{
				"name": "avg_cpu_used_rto", "metric": true, "dimension": false, "metricType": "BASIC", "unit": "%",
				"desc":         "CPU Utilization Average",
				"aggregations": map[string]any{"Min1": allAgg, "Min5": allAgg, "Day1": []any{"AVG"}},
			},
			map[string]any{"name": "user_rto", "metric": true, "dimension": false, "metricType": "EXTENDED", "aggregations": map[string]any{}},
		},
	}
)

// prodName 만으로는 400 이다 — cw_key 가 빠지면 여기서 깨진다. 괄호는 encodeURIComponent 가 두는 문자다.
func TestInsightSchemaSendsCwKey(t *testing.T) {
	h := newHarness(t, testProducts, ok(testSchema))

	svc := h.insight()
	p, err := svc.ResolveProduct(t.Context(), "server(vpc)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Schema(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /cw_fea/real/cw/api/schema/system/list",
		"GET /cw_fea/real/cw/api/schema?prodName=Server(VPC)&cw_key=460438474722512896",
	)
}

func TestInsightResolveProduct(t *testing.T) {
	for _, tc := range []struct{ ref, wantKey string }{
		{"460438474722512896", "460438474722512896"},
		{"System/Server(VPC)", "460438474722512896"},
		{"postgresql", "680818728480411648"},
	} {
		h := newHarness(t, testProducts)
		p, err := h.insight().ResolveProduct(t.Context(), tc.ref)
		if err != nil || Str(p, "cw_key") != tc.wantKey {
			t.Errorf("%q: %v, %v", tc.ref, p, err)
		}
	}

	h := newHarness(t, testProducts)
	_, err := h.insight().ResolveProduct(t.Context(), "load balancer")
	wantErr(t, err, "후보: Load Balancer Monitor(VPC), Load Balancer Target Group(VPC)")

	h = newHarness(t, testProducts)
	_, err = h.insight().ResolveProduct(t.Context(), "999")
	wantErr(t, err, "cw_key '999' 없음")
}

// 없는 metric·dimension 은 서버가 에러 대신 200 + [] 를 준다. 데이터 요청 전에 막는다.
func TestValidateQuery(t *testing.T) {
	m := testSchema
	for _, tc := range []struct {
		metric      string
		dims        map[string]string
		interval    string
		aggregation string
		want        string
	}{
		{"nope", map[string]string{"instanceNo": "1"}, "Min5", "AVG", "metric 'nope' 없음"},
		{"avg_cpu_used_rto", map[string]string{"instanceNo": "1", "foo": "1"}, "Min5", "AVG", "dimension 'foo' 없음 — 가능: instanceNo, type"},
		{"avg_cpu_used_rto", map[string]string{"type": "svr"}, "Min5", "AVG", "id dimension instanceNo= 가 필요하다"},
		{"avg_cpu_used_rto", map[string]string{"instanceNo": "1"}, "Day1", "MAX", "Day1 집계는 AVG 만 된다"},
	} {
		_, _, err := ValidateQuery(m, "Server(VPC)", tc.metric, tc.dims, tc.interval, tc.aggregation)
		wantErr(t, err, tc.want)
	}

	field, idDims, err := ValidateQuery(m, "Server(VPC)", "avg_cpu_used_rto", map[string]string{"instanceNo": "1"}, "Min5", "MAX")
	if err != nil || Str(field, "unit") != "%" || len(idDims) != 1 || idDims[0] != "instanceNo" {
		t.Errorf("field=%v idDims=%v err=%v", field, idDims, err)
	}
	// 스키마에 집계 목록이 없는 interval 은 서버 판단에 맡긴다
	if _, _, err := ValidateQuery(m, "Server(VPC)", "avg_cpu_used_rto", map[string]string{"instanceNo": "1"}, "Hour2", "MAX"); err != nil {
		t.Errorf("Hour2: %v", err)
	}
}

func TestInsightQueryBodyIsMilliseconds(t *testing.T) {
	h := newHarness(t, ok([]any{[]any{1791368700000, 6.42}}))

	start := time.UnixMilli(1791358200000)
	data, err := h.insight().Query(t.Context(), InsightQuery{
		TimeStart: start.UnixMilli(), TimeEnd: start.Add(3 * time.Hour).UnixMilli(), CwKey: "460438474722512896",
		Metric: "avg_cpu_used_rto", Interval: "Min5", Aggregation: "AVG", Dimensions: map[string]string{"instanceNo": "12345678"},
	})
	if err != nil || len(data) != 1 {
		t.Fatalf("data=%v err=%v", data, err)
	}
	h.wantTails("POST /cw_fea/real/cw/api/data/query")
	h.wantBody(0, `{"timeStart":1791358200000,"timeEnd":1791369000000,"cw_key":"460438474722512896",`+
		`"metric":"avg_cpu_used_rto","interval":"Min5","aggregation":"AVG","dimensions":{"instanceNo":"12345678"}}`)
}

func TestInsightExtendedStatus(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"enabled": false, "instanceId": "12345678"}}))

	enabled, err := h.insight().ExtendedEnabled(t.Context(), "460438474722512896", "12345678")
	if err != nil || enabled {
		t.Fatalf("enabled=%v err=%v", enabled, err)
	}
	h.wantTails("GET /cw_fea/real/cw/api/schema/extended/status?cw_key=460438474722512896&instanceIds=12345678")
}

func TestInsightTopMapsAlias(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"hostName": "w1"}}))

	if _, err := h.insight().Top(t.Context(), "mem"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /cw_fea/real/cw/api/servers/top?query=mem_usert")

	_, err := h.insight().Top(t.Context(), "disk")
	wantErr(t, err, "top 기준은 cpu|mem|fs 중 하나다: 'disk'")
}

func TestInsightEventsPagesUntilTotalRecords(t *testing.T) {
	ev := map[string]any{"ruleName": "cpu-high"}
	h := newHarness(t,
		ok(map[string]any{"events": []any{ev}, "totalRecords": 2}),
		ok(map[string]any{"events": []any{ev}, "totalRecords": 2}),
	)

	start := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	events, err := h.insight().Events(t.Context(), start, start.Add(6*Day))
	if err != nil || len(events) != 2 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	h.wantBody(0, `{"startTime":1790812800000,"endTime":1791331200000,"pageNum":1,"pageSize":100}`)
	h.wantBody(1, `{"startTime":1790812800000,"endTime":1791331200000,"pageNum":2,"pageSize":100}`)
}

// { code, msg } 는 4xx 로 온다. HTTP 검사를 먼저 하면 'HTTP 400 — <원문>' 으로 뭉개진다.
func TestInsightCodeMsgBeatsHTTPStatus(t *testing.T) {
	h := newHarness(t, rawStub(400, `{"code":400,"msg":"Invalid product name x"}`))

	_, err := h.insight().Products(t.Context())
	if err == nil || err.Error() != "API error — 400 Invalid product name x" {
		t.Fatalf("err = %v", err)
	}
}

// 없는 eventId·ruleId 는 200 + [] 다. 빈 목록이 아니라 '없음' 에러여야 한다.
func TestInsightEventByID(t *testing.T) {
	h := newHarness(t, ok([]any{map[string]any{"eventId": "ev1", "ruleId": 123}}), ok([]any{}))

	events, err := h.insight().EventByID(t.Context(), "ev1", "123")
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	h.wantBody(0, `{"eventId":"ev1","ruleId":"123"}`)

	_, err = h.insight().EventByID(t.Context(), "nope", "123")
	wantErr(t, err, "이벤트 'nope' (rule 123) 없음")
	h.wantTails("POST /cw_fea/real/cw/api/event/searchById", "POST /cw_fea/real/cw/api/event/searchById")
}

func TestInsightRuleGroupsPagesUntilTotalPages(t *testing.T) {
	g := map[string]any{"groupName": "cpu-high"}
	h := newHarness(t,
		ok(map[string]any{"ruleGroups": []any{g}, "totalPages": 2}),
		ok(map[string]any{"ruleGroups": []any{g}, "totalPages": 2}),
	)

	groups, err := h.insight().RuleGroups(t.Context(), "460438474722512896")
	if err != nil || len(groups) != 2 {
		t.Fatalf("groups=%v err=%v", groups, err)
	}
	h.wantBody(0, `{"prodKey":"460438474722512896","pageSize":100,"pageNum":1}`)
	h.wantBody(1, `{"prodKey":"460438474722512896","pageSize":100,"pageNum":2}`)
}

func TestInsightDetailPaths(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"ruleGroup": map[string]any{"id": "77"}}), ok(map[string]any{"id": "88"}))

	svc := h.insight()
	if g, err := svc.RuleGroup(t.Context(), "460438474722512896", "77"); err != nil || Str(g, "id") != "77" {
		t.Fatalf("rule=%v err=%v", g, err)
	}
	if g, err := svc.MonitorGroup(t.Context(), "460438474722512896", "88"); err != nil || Str(g, "id") != "88" {
		t.Fatalf("monitor=%v err=%v", g, err)
	}
	h.wantTails(
		"GET /cw_fea/real/cw/api/rule/group/ruleGrp/query/460438474722512896/77",
		"GET /cw_fea/real/cw/api/rule/group/monitor/460438474722512896/88",
	)
}

// 초로 보내면 에러 없이 빈 목록이다(ms 로 읽혀 몇 분짜리 구간이 된다). ms 를 고정한다.
func TestInsightMaintenancesSendsMilliseconds(t *testing.T) {
	h := newHarness(t,
		ok(map[string]any{"data": []any{map[string]any{"id": "a"}}, "pageNumTotal": 2}),
		ok(map[string]any{"data": []any{map[string]any{"id": "b"}}, "pageNumTotal": 2}),
	)

	start := time.UnixMilli(1791350000000)
	pms, err := h.insight().Maintenances(t.Context(), start, start.Add(Day), "endTime")
	if err != nil || len(pms) != 2 {
		t.Fatalf("pms=%v err=%v", pms, err)
	}
	h.wantTails(
		"GET /cw_fea/real/cw/api/planned-maintenances?pageNum=1&pageSize=100&from=1791350000000&to=1791436400000&timeType=endTime",
		"GET /cw_fea/real/cw/api/planned-maintenances?pageNum=2&pageSize=100&from=1791350000000&to=1791436400000&timeType=endTime",
	)
}
