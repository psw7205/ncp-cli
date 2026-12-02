package api

import (
	"strings"
	"testing"
	"time"
)

var tracerNow = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)

func TestTracerActivitiesSendsMillisBody(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"page": 0, "hasMore": false, "items": []any{map[string]any{"historyId": "h1"}}}))
	q, err := NewTracerQuery(tracerNow.Add(-Day), tracerNow, "", 2, tracerNow)
	if err != nil {
		t.Fatal(err)
	}

	d, err := h.tracer().Activities(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	h.wantTails("POST /api/v1/activities")
	h.wantBody(0, `{"fromEventTime":1796083200000,"toEventTime":1796169600000,"page":2,"size":100}`)
	if got := Str(Objs(d, "items")[0], "historyId"); got != "h1" {
		t.Errorf("items 언랩: %v", d)
	}
}

func TestTracerActivitiesSendsNRN(t *testing.T) {
	h := newHarness(t, ok(map[string]any{"items": []any{}}))
	q, _ := NewTracerQuery(tracerNow.Add(-Day), tracerNow, "nrn:PUB:VPCServer:KR:1:Server/2", 0, tracerNow)

	if _, err := h.tracer().Activities(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.calls[0].Body, `"nrn":"nrn:PUB:VPCServer:KR:1:Server/2"`) {
		t.Errorf("body = %s", h.calls[0].Body)
	}
}

// 보관 기간 밖 구간은 API 가 에러 없이 빈 목록을 준다 — 왕복 전에 거부해야 "없음" 으로 읽히지 않는다.
func TestTracerQueryRejectsWindowOutsideRetention(t *testing.T) {
	if _, err := NewTracerQuery(tracerNow.Add(-120*Day), tracerNow.Add(-91*Day), "", 0, tracerNow); err == nil ||
		!strings.Contains(err.Error(), "90일") {
		t.Errorf("err = %v", err)
	}
	if _, err := NewTracerQuery(tracerNow.Add(-120*Day), tracerNow.Add(-89*Day), "", 0, tracerNow); err != nil {
		t.Errorf("끝이 보관 기간 안이면 받아야 한다: %v", err)
	}
}

// 남의 계정·잘못된 형식의 NRN 은 403 `Unauthorized {0}.` 라 자격증명 오류처럼 보인다.
func TestTracerForbiddenNRNPointsAtNRN(t *testing.T) {
	forbidden := `{"error":{"errorCode":403,"message":"Unauthorized {0}."}}`
	h := newHarness(t, rawStub(403, forbidden), rawStub(403, forbidden))
	withNRN, _ := NewTracerQuery(tracerNow.Add(-Day), tracerNow, "nrn:PUB:VPCServer:KR:0:Server/2", 0, tracerNow)
	without, _ := NewTracerQuery(tracerNow.Add(-Day), tracerNow, "", 0, tracerNow)

	_, err := h.tracer().Activities(t.Context(), withNRN)
	wantErr(t, err, "nrn 이 이 계정 리소스의 것인지")
	_, err = h.tracer().Activities(t.Context(), without)
	wantErr(t, err, "Unauthorized {0}.")
	if strings.Contains(err.Error(), "nrn") {
		t.Errorf("nrn 을 안 줬는데 nrn 을 의심하게 한다: %v", err)
	}
}
