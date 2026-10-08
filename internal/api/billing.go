// Billing (Cost and Usage) — signature v2 계열. host 는 origin 이고 `/billing/v1` 은 pathWithQuery 에
// 붙여 서명 입력에 들어가게 한다.
//
// 성공 봉투는 VPC 와 같은 `{action}Response` 래퍼지만, 파라미터 검증 실패는 apigw 의 `{ error }` 가
// 아니라 HTTP 400 + `{ responseError: { returnCode, returnMessage } }` 로 온다.
//
// 같은 host 의 Discount API(`/billing/v1/discount/*`)는 이 계정 유형에서 400 `2300 You cannot call the
// discount API` 로 막혀 있어 붙이지 않았다 — 검증할 수 없는 응답 구조를 추측으로 옮기지 않는다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/platform-costandusage

package api

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	billingHost     = "https://billingapi.apigw.ntruss.com"
	billingTimeout  = 20 * time.Second
	billingBase     = "/billing/v1/cost"
	billingPageSize = 1000

	billingMaxMonths = 3
	billingMaxDays   = 90
)

type Billing struct {
	c    *Client
	host string
}

func NewBilling(c *Client) *Billing { return &Billing{c: c, host: billingHost} }

// get — responseError 는 400 으로 오므로 HTTP 검사보다 먼저 본다.
func (s *Billing) get(ctx context.Context, pathWithQuery string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, billingTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, "GET", pathWithQuery, nil)
	if err != nil {
		return nil, err
	}
	if err := gatewayError(r); err != nil {
		return nil, err
	}
	m, isObj := r.JSON.(map[string]any)
	if e := Obj(m, "responseError"); e != nil {
		return nil, &APIError{Raw: strings.TrimSpace(Str(e, "returnCode") + " " + Str(e, "returnMessage"))}
	}
	if err := httpFailure(r); err != nil {
		return nil, err
	}
	if !isObj {
		return nil, &HTTPError{Status: r.Status, Text: r.Text}
	}
	return m, nil
}

// listAll — pageNo 는 1부터다(0 은 906 으로 거부된다). 범위를 넘긴 페이지는 에러가 아니라 빈 목록이다.
func (s *Billing) listAll(ctx context.Context, action, listKey, query string) ([]map[string]any, error) {
	out := []map[string]any{}
	for pageNo := 1; ; pageNo++ {
		q := fmt.Sprintf("%s&pageNo=%d&pageSize=%d&responseFormatType=json", query, pageNo, billingPageSize)
		d, err := s.get(ctx, billingBase+"/"+action+"?"+q)
		if err != nil {
			return nil, err
		}
		res := Obj(d, action+"Response")
		batch := Objs(res, listKey)
		out = append(out, batch...)
		if len(batch) == 0 || float64(len(out)) >= Num(res, "totalRows") {
			return out, nil
		}
	}
}

// DemandCosts 는 월별 청구 비용이다. query 는 MonthRange 의 결과다.
func (s *Billing) DemandCosts(ctx context.Context, query string) ([]map[string]any, error) {
	return s.listAll(ctx, "getDemandCostList", "demandCostList", query)
}

// ProductDemandCosts 는 서비스(상품 분류)별 청구 비용이다. query 는 MonthRange 의 결과다.
func (s *Billing) ProductDemandCosts(ctx context.Context, query string) ([]map[string]any, error) {
	return s.listAll(ctx, "getProductDemandCostList", "productDemandCostList", query)
}

// DailyUsage 는 계약별 일 사용량이다. query 는 DayRange 의 결과, itemKind 는 상품 품목 코드(BST 등)다.
func (s *Billing) DailyUsage(ctx context.Context, query, itemKind string) ([]map[string]any, error) {
	if itemKind != "" {
		query += "&productItemKindCode=" + encodeURIComponent(strings.ToUpper(itemKind))
	}
	return s.listAll(ctx, "getContractUsageListByDaily", "contractUsageListByDaily", query)
}

// 청구 월·사용일은 KST 기준이다. UTC 로 계산하면 매월 1일 00~09시에 전월이 기본값이 된다.
var kst = time.FixedZone("KST", 9*60*60)

func CurrentMonth(now time.Time) string { return now.In(kst).Format("200601") }

// Yesterday — 당일 사용량은 아직 집계 전이라 0건이다(실호출 확인). 기본값은 KST 어제다.
func Yesterday(now time.Time) string { return now.In(kst).AddDate(0, 0, -1).Format("20060102") }

var monthPattern = regexp.MustCompile(`^\d{4}(0[1-9]|1[0-2])$`)

func monthIndex(m string) int {
	y, _ := strconv.Atoi(m[:4])
	mo, _ := strconv.Atoi(m[4:])
	return y*12 + mo - 1
}

// MonthRange — 서버도 같은 규칙을 400 으로 거부하지만(2202 형식, 2203 기간, 2205 순서) 왕복 전에
// 거른다. 기간 한도는 양 끝 월을 포함해 3개월이다 — 202607..202609 는 통과, 202606..202609 는 2203.
// 빈 start 는 이번 달, 빈 end 는 start 다.
func MonthRange(start, end string, now time.Time) (string, error) {
	if start == "" {
		start = CurrentMonth(now)
	}
	if end == "" {
		end = start
	}
	for _, m := range []string{start, end} {
		if !monthPattern.MatchString(m) {
			return "", fmt.Errorf("월은 yyyyMM 형식이어야 한다: '%s'", m)
		}
	}
	span := monthIndex(end) - monthIndex(start) + 1
	if span < 1 {
		return "", fmt.Errorf("시작 월 %s 이 끝 월 %s 보다 늦다", start, end)
	}
	if span > billingMaxMonths {
		return "", fmt.Errorf("한 번에 %d개월까지 조회할 수 있다 (%s..%s 는 %d개월)", billingMaxMonths, start, end, span)
	}
	return "startMonth=" + start + "&endMonth=" + end, nil
}

// 없는 날짜(20261306)를 서버는 에러가 아니라 0건으로 돌려준다. 왕복 전에 거른다.
func parseDay(s string) (time.Time, error) {
	d, err := time.Parse("20060102", s)
	if err != nil || d.Format("20060102") != s {
		return time.Time{}, fmt.Errorf("일자는 실재하는 yyyyMMdd 여야 한다: '%s'", s)
	}
	return d, nil
}

// DayRange — 일 단위 한도는 월 단위의 "3개월" 과 다르다. 양 끝 포함 90일이다(20260709..20261006
// 통과, 하루 늘리면 2203). 빈 start 는 KST 어제, 빈 end 는 start 다.
func DayRange(start, end string, now time.Time) (string, error) {
	if start == "" {
		start = Yesterday(now)
	}
	if end == "" {
		end = start
	}
	from, err := parseDay(start)
	if err != nil {
		return "", err
	}
	to, err := parseDay(end)
	if err != nil {
		return "", err
	}
	span := int(to.Sub(from)/Day) + 1
	if span < 1 {
		return "", fmt.Errorf("시작일 %s 이 끝일 %s 보다 늦다", start, end)
	}
	if span > billingMaxDays {
		return "", fmt.Errorf("한 번에 %d일까지 조회할 수 있다 (%s..%s 는 %d일)", billingMaxDays, start, end, span)
	}
	return "useStartDay=" + start + "&useEndDay=" + end, nil
}
