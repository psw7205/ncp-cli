// Cloud Insight — signature v2 계열, host 에 path prefix 가 없다. 성공은 래퍼 없는 JSON(배열 또는
// 객체)이고 실패는 `{ code, msg }` 다(예: 400 `Invalid product name`).
//
// 조회 실수가 에러가 아니라 **200 + 빈 배열**로 돌아온다. 없는 metric 이름, 존재하지 않는 dimension
// 값, 보관 기간을 지난 구간 모두 같다. 그래서 지표 조회는 스키마로 metric·dimension·집계를 먼저
// 검증한다(ValidateQuery).
//
// 공식 스펙: https://api.ncloud-docs.com/docs/management-cloudinsight

package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	insightHost    = "https://cw.apigw.ntruss.com"
	insightTimeout = 30 * time.Second
	insightBase    = "/cw_fea/real/cw/api"
)

type Insight struct {
	c    *Client
	host string
}

func NewInsight(c *Client) *Insight { return &Insight{c: c, host: insightHost} }

// call — `{ code, msg }` 는 4xx 로 오므로 HTTP 검사보다 먼저 본다.
func (s *Insight) call(ctx context.Context, method, path string, body any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, insightTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, method, insightBase+path, body)
	if err != nil {
		return nil, err
	}
	if err := gatewayError(r); err != nil {
		return nil, err
	}
	if m, isObj := r.JSON.(map[string]any); isObj && !r.OK {
		if _, has := m["msg"]; has {
			return nil, &APIError{Raw: strings.TrimSpace(Str(m, "code") + " " + Str(m, "msg"))}
		}
	}
	if err := httpFailure(r); err != nil {
		return nil, err
	}
	return r.JSON, nil
}

func (s *Insight) callObj(ctx context.Context, method, path string, body any) (map[string]any, error) {
	v, err := s.call(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("응답이 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

func (s *Insight) Products(ctx context.Context) ([]map[string]any, error) {
	v, err := s.call(ctx, "GET", "/schema/system/list", nil)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

var cwKeyPattern = regexp.MustCompile(`^\d+$`)

// systemPrefix — 스키마 조회 응답은 prodName 에 `System/` 을 붙여 준다. 그 값을 그대로 넣어도 찾게 한다.
var systemPrefix = regexp.MustCompile(`(?i)^System/`)

// ResolveProduct 는 cw_key 또는 이름(대소문자 무시)을 받는다. 정확히 같은 이름이 없으면 부분 일치가
// 하나일 때만 고른다.
func (s *Insight) ResolveProduct(ctx context.Context, ref string) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New("product(cw_key 또는 이름)가 필요하다 — 'ncp insight products' 로 확인")
	}
	products, err := s.Products(ctx)
	if err != nil {
		return nil, err
	}
	if cwKeyPattern.MatchString(ref) {
		for _, p := range products {
			if Str(p, "cw_key") == ref {
				return p, nil
			}
		}
		return nil, fmt.Errorf("cw_key '%s' 없음 — 'ncp insight products' 로 확인", ref)
	}

	want := strings.ToLower(systemPrefix.ReplaceAllString(ref, ""))
	var near []map[string]any
	for _, p := range products {
		name := strings.ToLower(Str(p, "prodName"))
		if name == want {
			return p, nil
		}
		if strings.Contains(name, want) {
			near = append(near, p)
		}
	}
	if len(near) == 1 {
		return near[0], nil
	}
	hint := " — 'ncp insight products' 로 확인"
	if len(near) > 1 {
		names := make([]string, 0, len(near))
		for _, p := range near {
			names = append(names, Str(p, "prodName"))
		}
		hint = " — 후보: " + strings.Join(names, ", ")
	}
	return nil, fmt.Errorf("product '%s' 없음%s", ref, hint)
}

// Schema — prodName 만으로는 400 이다. cw_key 를 함께 주면 prodName 값은 검증하지 않는다(실호출 확인).
func (s *Insight) Schema(ctx context.Context, product map[string]any) (map[string]any, error) {
	q := "prodName=" + encodeURIComponent(Str(product, "prodName")) + "&cw_key=" + encodeURIComponent(Str(product, "cw_key"))
	return s.callObj(ctx, "GET", "/schema?"+q, nil)
}

// ExtendedEnabled — EXTENDED 지표는 인스턴스별 수집 설정이 꺼져 있으면 빈 배열이다. 상태 목록에
// 그 인스턴스가 없으면 판단하지 않고 true 로 둔다.
func (s *Insight) ExtendedEnabled(ctx context.Context, cwKey, instanceID string) (bool, error) {
	q := "cw_key=" + encodeURIComponent(cwKey) + "&instanceIds=" + encodeURIComponent(instanceID)
	v, err := s.call(ctx, "GET", "/schema/extended/status?"+q, nil)
	if err != nil {
		return false, err
	}
	for _, st := range AsObjs(v) {
		if Str(st, "instanceId") == instanceID {
			if enabled, isBool := st["enabled"].(bool); isBool && !enabled {
				return false, nil
			}
		}
	}
	return true, nil
}

// InsightQuery 는 지표 조회 요청 바디다. 시각은 **ms** 다.
type InsightQuery struct {
	TimeStart   int64             `json:"timeStart"`
	TimeEnd     int64             `json:"timeEnd"`
	CwKey       string            `json:"cw_key"`
	Metric      string            `json:"metric"`
	Interval    string            `json:"interval"`
	Aggregation string            `json:"aggregation"`
	Dimensions  map[string]string `json:"dimensions"`
}

// Query 는 `[[ts, value], ...]` 시계열을 준다.
func (s *Insight) Query(ctx context.Context, q InsightQuery) ([]any, error) {
	v, err := s.call(ctx, "POST", "/data/query", q)
	if err != nil {
		return nil, err
	}
	a, _ := v.([]any)
	if a == nil {
		a = []any{}
	}
	return a, nil
}

// TopMetrics 는 `insight top` 의 별칭과 서버가 받는 metric 이름이다. 순서가 에러 문장의 순서다.
var TopMetrics = []struct{ Alias, Metric string }{
	{"cpu", "avg_cpu_used_rto"}, {"mem", "mem_usert"}, {"fs", "avg_fs_usert"},
}

func (s *Insight) Top(ctx context.Context, by string) ([]map[string]any, error) {
	var aliases []string
	for _, t := range TopMetrics {
		if t.Alias == by {
			v, err := s.call(ctx, "POST", "/servers/top?query="+t.Metric, nil)
			if err != nil {
				return nil, err
			}
			return AsObjs(v), nil
		}
		aliases = append(aliases, t.Alias)
	}
	return nil, fmt.Errorf("top 기준은 %s 중 하나다: '%s'", strings.Join(aliases, "|"), by)
}

type insightEventQuery struct {
	StartTime int64 `json:"startTime"`
	EndTime   int64 `json:"endTime"`
	PageNum   int   `json:"pageNum"`
	PageSize  int   `json:"pageSize"`
}

// Events — pageNum 은 1부터, totalRecords 를 채우거나 빈 페이지가 올 때까지 넘긴다.
func (s *Insight) Events(ctx context.Context, start, end time.Time) ([]map[string]any, error) {
	out := []map[string]any{}
	for pageNum := 1; ; pageNum++ {
		page, err := s.callObj(ctx, "POST", "/event/search", insightEventQuery{
			StartTime: start.UnixMilli(), EndTime: end.UnixMilli(), PageNum: pageNum, PageSize: 100,
		})
		if err != nil {
			return nil, err
		}
		batch := Objs(page, "events")
		out = append(out, batch...)
		if len(batch) == 0 || float64(len(out)) >= Num(page, "totalRecords") {
			return out, nil
		}
	}
}

type insightEventByID struct {
	EventID string `json:"eventId"`
	RuleID  string `json:"ruleId"`
}

// EventByID — 없는 eventId·ruleId 도 200 + [] 다. 데이터타입 문서는 startTime·endTime 을 Required 로
// 적었지만 요청 예시는 두 id 만 보내고 서버도 그것을 받는다.
func (s *Insight) EventByID(ctx context.Context, eventID, ruleID string) ([]map[string]any, error) {
	if eventID == "" || ruleID == "" {
		return nil, errors.New("eventId 와 ruleId 가 필요하다 — 'ncp insight events' 로 확인")
	}
	v, err := s.call(ctx, "POST", "/event/searchById", insightEventByID{EventID: eventID, RuleID: ruleID})
	if err != nil {
		return nil, err
	}
	events := AsObjs(v)
	if len(events) == 0 {
		return nil, fmt.Errorf("이벤트 '%s' (rule %s) 없음 — 'ncp insight events' 로 확인", eventID, ruleID)
	}
	return events, nil
}

type insightRuleGroupQuery struct {
	ProdKey  string `json:"prodKey"`
	PageSize int    `json:"pageSize"`
	PageNum  int    `json:"pageNum"`
}

// RuleGroups — 없는 prodKey 도 에러가 아니라 빈 목록이다. 호출 전에 ResolveProduct 를 거친다.
// pageNum 은 1부터, totalPages 까지 넘긴다.
func (s *Insight) RuleGroups(ctx context.Context, prodKey string) ([]map[string]any, error) {
	out := []map[string]any{}
	for pageNum := 1; ; pageNum++ {
		page, err := s.callObj(ctx, "POST", "/rule/group/ruleGrp/query", insightRuleGroupQuery{ProdKey: prodKey, PageSize: 100, PageNum: pageNum})
		if err != nil {
			return nil, err
		}
		batch := Objs(page, "ruleGroups")
		out = append(out, batch...)
		if len(batch) == 0 || float64(pageNum) >= Num(page, "totalPages") {
			return out, nil
		}
	}
}

func (s *Insight) RuleGroup(ctx context.Context, prodKey, id string) (map[string]any, error) {
	if id == "" {
		return nil, errors.New("Event Rule id 가 필요하다 — 'ncp insight rules' 로 확인")
	}
	d, err := s.callObj(ctx, "GET", "/rule/group/ruleGrp/query/"+encodeURIComponent(prodKey)+"/"+encodeURIComponent(id), nil)
	if err != nil {
		return nil, err
	}
	g := Obj(d, "ruleGroup")
	if g == nil {
		return nil, fmt.Errorf("응답에 ruleGroup 이 없다: %s", truncate(AsStr(d), 200))
	}
	return g, nil
}

// MonitorGroups — RuleGroups 와 같이 없는 prodKey 가 빈 배열이다.
func (s *Insight) MonitorGroups(ctx context.Context, prodKey string) ([]map[string]any, error) {
	v, err := s.call(ctx, "GET", "/rule/group/monitor/"+encodeURIComponent(prodKey), nil)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

func (s *Insight) MonitorGroup(ctx context.Context, prodKey, id string) (map[string]any, error) {
	if id == "" {
		return nil, errors.New("감시 대상 그룹 id 가 필요하다 — 'ncp insight monitor-groups' 로 확인")
	}
	return s.callObj(ctx, "GET", "/rule/group/monitor/"+encodeURIComponent(prodKey)+"/"+encodeURIComponent(id), nil)
}

// Recipients 는 통보 대상자(personalNotification true)와 통보 그룹이 섞인 배열이다.
func (s *Insight) Recipients(ctx context.Context) ([]map[string]any, error) {
	v, err := s.call(ctx, "GET", "/rule/notify/groups", nil)
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

// Maintenances — from·to 는 **ms** 다. 초를 보내면 에러 없이 빈 목록이다(ms 로 읽혀 몇 분짜리
// 구간이 된다). 구간이 31일 이상이면 서버가 400 을 준다. timeType 은 구간을 시작·종료 중 어느
// 시각에 거는지다.
func (s *Insight) Maintenances(ctx context.Context, start, end time.Time, timeType string) ([]map[string]any, error) {
	out := []map[string]any{}
	for pageNum := 1; ; pageNum++ {
		q := fmt.Sprintf("pageNum=%d&pageSize=100&from=%d&to=%d&timeType=%s", pageNum, start.UnixMilli(), end.UnixMilli(), encodeURIComponent(timeType))
		page, err := s.callObj(ctx, "GET", "/planned-maintenances?"+q, nil)
		if err != nil {
			return nil, err
		}
		batch := Objs(page, "data")
		out = append(out, batch...)
		if len(batch) == 0 || float64(pageNum) >= Num(page, "pageNumTotal") {
			return out, nil
		}
	}
}

// insightIntervals 는 가이드(cloudinsight-spec §데이터 집계 주기별 권장 조회 기간)의 표다. 보관 기간을
// 넘긴 구간은 빈 배열로 오므로, 자동 선택은 기간과 보관 기간을 둘 다 만족하는 가장 촘촘한 주기를
// 고르고 명시값은 거부한다.
var insightIntervals = []struct {
	name          string
	retentionDays int
	maxSpan       time.Duration
}{
	{"Min1", 8, time.Hour},
	{"Min5", 31, 6 * time.Hour},
	{"Min30", 92, 7 * Day},
	{"Hour2", 183, 7 * Day},
	{"Day1", 365, math.MaxInt64},
}

func PickInterval(start, end time.Time, explicit string, now time.Time) (string, error) {
	age := now.Sub(start)
	if explicit != "" {
		var names []string
		for _, iv := range insightIntervals {
			names = append(names, iv.name)
			if !strings.EqualFold(iv.name, explicit) {
				continue
			}
			if age > time.Duration(iv.retentionDays)*Day {
				return "", fmt.Errorf("%s 데이터는 %d일만 보관된다 — 시작 %s 은 빈 결과가 된다", iv.name, iv.retentionDays, ISOSeconds(start))
			}
			return iv.name, nil
		}
		return "", fmt.Errorf("interval 은 %s 중 하나다: '%s'", strings.Join(names, "|"), explicit)
	}
	for _, iv := range insightIntervals {
		if age <= time.Duration(iv.retentionDays)*Day && end.Sub(start) <= iv.maxSpan {
			return iv.name, nil
		}
	}
	last := insightIntervals[len(insightIntervals)-1]
	return "", fmt.Errorf("Cloud Insight 는 %d일까지만 보관한다: %s", last.retentionDays, ISOSeconds(start))
}

// ValidateQuery 는 스키마로 metric·dimension·집계를 검증한다. 서버는 이 실수들을 에러가 아니라 빈
// 배열로 돌려준다. 통과하면 metric 필드와 id dimension 이름 목록을 준다.
func ValidateQuery(schema map[string]any, prodName, metric string, dims map[string]string, interval, aggregation string) (field map[string]any, idDims []string, err error) {
	fields := Objs(schema, "fields")
	var dimNames []string
	for _, f := range fields {
		if Bool(f, "metric") && Str(f, "name") == metric && field == nil {
			field = f
		}
		if Bool(f, "dimension") {
			dimNames = append(dimNames, Str(f, "name"))
		}
		if Bool(f, "idDimension") {
			idDims = append(idDims, Str(f, "name"))
		}
	}
	if field == nil {
		return nil, nil, fmt.Errorf("metric '%s' 없음 — 'ncp insight metrics \"%s\"' 로 확인", metric, prodName)
	}

	var unknown []string
	for k := range dims {
		if !slices.Contains(dimNames, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, nil, fmt.Errorf("dimension '%s' 없음 — 가능: %s", strings.Join(unknown, ", "), strings.Join(dimNames, ", "))
	}
	var missing []string
	for _, d := range idDims {
		if dims[d] == "" {
			missing = append(missing, d+"=")
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("id dimension %s 가 필요하다", strings.Join(missing, " "))
	}

	if allowed := StrList(field, "aggregations", interval); len(allowed) > 0 && !slices.Contains(allowed, aggregation) {
		return nil, nil, fmt.Errorf("%s 의 %s 집계는 %s 만 된다: '%s'", metric, interval, strings.Join(allowed, "|"), aggregation)
	}
	return field, idDims, nil
}
