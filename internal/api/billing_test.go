package api

import (
	"testing"
	"time"
)

func TestCurrentMonthIsKST(t *testing.T) {
	for _, tc := range []struct{ now, want string }{
		// UTC 로는 전월인 1일 새벽에도 이번 달을 고른다
		{"2026-09-30T15:30:00Z", "202610"},
		{"2026-09-30T14:59:59Z", "202609"},
		{"2026-12-31T15:00:00Z", "202701"},
	} {
		now, _ := time.Parse(time.RFC3339, tc.now)
		if got := CurrentMonth(now); got != tc.want {
			t.Errorf("CurrentMonth(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}
}

// 당일 사용량은 집계 전이라 0건이다. 기본일은 KST 어제다.
func TestYesterdayIsKST(t *testing.T) {
	for _, tc := range []struct{ now, want string }{
		{"2026-10-06T15:30:00Z", "20261006"},
		{"2026-10-06T14:59:59Z", "20261005"},
		{"2026-12-31T15:00:00Z", "20261231"},
	} {
		now, _ := time.Parse(time.RFC3339, tc.now)
		if got := Yesterday(now); got != tc.want {
			t.Errorf("Yesterday(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}
}

// 경계는 실호출로 확인했다: 202607..202609 는 200, 202606..202609 는 2203.
func TestMonthRange(t *testing.T) {
	now := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ start, end, want string }{
		{"202607", "202609", "startMonth=202607&endMonth=202609"},
		{"202611", "202701", "startMonth=202611&endMonth=202701"},
		{"202609", "", "startMonth=202609&endMonth=202609"},
		{"", "", "startMonth=202610&endMonth=202610"},
	} {
		got, err := MonthRange(tc.start, tc.end, now)
		if err != nil || got != tc.want {
			t.Errorf("MonthRange(%q, %q) = %q, %v; want %q", tc.start, tc.end, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ start, end, want string }{
		{"202606", "202609", "3개월까지"},
		{"2026-09", "", "yyyyMM"},
		{"202613", "", "yyyyMM"},
		{"202609&x=1", "", "yyyyMM"},
		{"202609", "202607", "늦다"},
	} {
		_, err := MonthRange(tc.start, tc.end, now)
		wantErr(t, err, tc.want)
	}
}

// 경계는 실호출로 확인했다: 20260709..20261006(90일)은 200, 20260708 부터는 2203.
// 서버는 없는 날짜를 에러 없이 0건으로 돌려준다.
func TestDayRange(t *testing.T) {
	now := time.Date(2026, 10, 6, 15, 30, 0, 0, time.UTC)
	for _, tc := range []struct{ start, end, want string }{
		{"20260709", "20261006", "useStartDay=20260709&useEndDay=20261006"},
		{"20261005", "", "useStartDay=20261005&useEndDay=20261005"},
		{"", "", "useStartDay=20261006&useEndDay=20261006"},
	} {
		got, err := DayRange(tc.start, tc.end, now)
		if err != nil || got != tc.want {
			t.Errorf("DayRange(%q, %q) = %q, %v; want %q", tc.start, tc.end, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ start, end, want string }{
		{"20260708", "20261006", "90일까지"},
		{"20261306", "", "실재하는 yyyyMMdd"},
		{"20260230", "", "실재하는 yyyyMMdd"},
		{"2026-10-05", "", "실재하는 yyyyMMdd"},
		{"20261006", "20261005", "늦다"},
	} {
		_, err := DayRange(tc.start, tc.end, now)
		wantErr(t, err, tc.want)
	}
}

func demandList(rows []any, totalRows int) stub {
	return ok(map[string]any{"getDemandCostListResponse": map[string]any{
		"totalRows": totalRows, "demandCostList": rows, "returnCode": "0",
	}})
}

func TestBillingPathIncludesBaseAndJSONFormat(t *testing.T) {
	h := newHarness(t, demandList([]any{map[string]any{"demandMonth": "202609"}}, 1))

	rows, err := h.billing().DemandCosts(t.Context(), "startMonth=202609&endMonth=202609")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /billing/v1/cost/getDemandCostList?startMonth=202609&endMonth=202609" +
		"&pageNo=1&pageSize=1000&responseFormatType=json")
	if len(rows) != 1 {
		t.Fatalf("got %v", rows)
	}
}

func TestBillingPagesUntilTotalRows(t *testing.T) {
	page := func(code string) stub {
		return ok(map[string]any{"getProductDemandCostListResponse": map[string]any{
			"totalRows": 2, "productDemandCostList": []any{map[string]any{"productDemandType": map[string]any{"code": code}}},
		}})
	}
	h := newHarness(t, page("A"), page("B"))

	rows, err := h.billing().ProductDemandCosts(t.Context(), "startMonth=202609&endMonth=202609")
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails(
		"GET /billing/v1/cost/getProductDemandCostList?startMonth=202609&endMonth=202609&pageNo=1&pageSize=1000&responseFormatType=json",
		"GET /billing/v1/cost/getProductDemandCostList?startMonth=202609&endMonth=202609&pageNo=2&pageSize=1000&responseFormatType=json",
	)
	if len(rows) != 2 {
		t.Fatalf("got %v", rows)
	}
}

// 범위를 넘긴 페이지는 에러가 아니라 빈 목록이다 — totalRows 가 틀려도 무한 루프가 되지 않는다.
func TestBillingStopsOnEmptyPage(t *testing.T) {
	h := newHarness(t, demandList([]any{}, 5))

	rows, err := h.billing().DemandCosts(t.Context(), "startMonth=202609&endMonth=202609")
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if rows == nil {
		t.Error("빈 결과는 nil 이 아니라 [] 여야 --json 이 null 을 내지 않는다")
	}
}

func TestBillingUsageUppercasesItemKind(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"getContractUsageListByDailyResponse": map[string]any{
		"totalRows": 0, "contractUsageListByDaily": []any{},
	}}))

	if _, err := h.billing().DailyUsage(t.Context(), "useStartDay=20261001&useEndDay=20261005", "bst"); err != nil {
		t.Fatal(err)
	}
	h.wantTails("GET /billing/v1/cost/getContractUsageListByDaily?useStartDay=20261001&useEndDay=20261005" +
		"&productItemKindCode=BST&pageNo=1&pageSize=1000&responseFormatType=json")
}

// 파라미터 오류는 400 + responseError 다. HTTP 검사를 먼저 하면 'HTTP 400 — <원문>' 으로 뭉개진다.
func TestBillingResponseErrorBeatsHTTPStatus(t *testing.T) {
	h := newHarness(t, rawStub(400, `{"responseError":{"returnCode":"2203","returnMessage":"Within 3 months."}}`))

	_, err := h.billing().DemandCosts(t.Context(), "startMonth=202609&endMonth=202609")
	if err == nil || err.Error() != "API error — 2203 Within 3 months." {
		t.Fatalf("err = %v", err)
	}
}

func TestBillingGatewayError(t *testing.T) {
	h := newHarness(t, rawStub(401, `{"error":{"errorCode":"200","message":"Authentication Failed"}}`))

	_, err := h.billing().DemandCosts(t.Context(), "startMonth=202609&endMonth=202609")
	wantErr(t, err, "API error — 200 / Authentication Failed")
}
