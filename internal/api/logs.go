// Cloud Log Analytics — signature v2 계열, host 에 path prefix 가 없고 리전이 URI 에 박힌다
// (`/api/{kr|sgn|jpn|uswn|den}-v1`). 봉투는 `{ code, message, result }` 이고 성공은 code 0 이다.
//
// 시각 파라미터는 문서가 "Unix Timestamp" 라고만 적었지만 **밀리초**여야 한다. 초로 보내면 에러가
// 아니라 0건이 온다(검색·기간별 로그 수 둘 다 실호출 확인).
//
// 공식 스펙: https://api.ncloud-docs.com/docs/analytics-cloudloganalytics

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	logsHost    = "https://cloudloganalytics.apigw.ntruss.com"
	logsTimeout = 30 * time.Second

	// 서버가 pageNo·pageSize 를 각각 1~100 으로 제한한다(범위 밖은 400). 검색은 1만 건이 상한이다.
	LogsPageSize = 100
	LogsMaxPages = 100
)

var logsRegions = []string{"kr", "sgn", "jpn", "uswn", "den"}

func LogsBasePath(region string) (string, error) {
	r := strings.ToLower(region)
	if !slices.Contains(logsRegions, r) {
		return "", fmt.Errorf("Cloud Log Analytics 미지원 리전 '%s' — 지원: %s", region, strings.Join(logsRegions, ", "))
	}
	return "/api/" + r + "-v1", nil
}

type Logs struct {
	c      *Client
	host   string
	region string
}

func NewLogs(c *Client, region string) *Logs { return &Logs{c: c, host: logsHost, region: region} }

// call — code 가 0 이 아닌 봉투는 400 으로도 오므로 HTTP 검사보다 먼저 본다. 성공이면 result 를 준다.
func (s *Logs) call(ctx context.Context, method, path string, body any) (any, error) {
	base, err := LogsBasePath(s.region)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, logsTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, method, base+path, body)
	if err != nil {
		return nil, err
	}
	if err := gatewayError(r); err != nil {
		return nil, err
	}
	// 서비스를 쓰지 않는 리전은 엔드포인트마다 봉투 없이 201 + 빈 본문을 준다(실호출: SGN·JPN 에서
	// capacity 까지 전부 그랬고 KR 은 정상). 0건으로 접으면 거짓 성공이 되고, HTTP 실패로 두면
	// 'HTTP 201 —' 이라 원인이 안 보인다.
	if r.OK && strings.TrimSpace(r.Text) == "" {
		return nil, fmt.Errorf("Cloud Log Analytics 가 리전 %s 에서 빈 응답을 줬다 (HTTP %d) — 이 리전에서 서비스를 이용 중인지 확인할 것 (NCP_REGION)", s.region, r.Status)
	}
	m, isObj := r.JSON.(map[string]any)
	if code, isNum := m["code"].(json.Number); isNum && code.String() != "0" {
		return nil, &APIError{Raw: strings.TrimSpace(code.String() + " " + Str(m, "message"))}
	}
	if err := httpFailure(r); err != nil {
		return nil, err
	}
	if !isObj {
		return nil, &HTTPError{Status: r.Status, Text: r.Text}
	}
	return m["result"], nil
}

func (s *Logs) callObj(ctx context.Context, method, path string, body any) (map[string]any, error) {
	v, err := s.call(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("응답 result 가 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

// LogCount — 로그 수가 "57,136" 처럼 천 단위 쉼표가 박힌 문자열로 온다.
func LogCount(v any) (int64, error) {
	if v == nil {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(AsStr(v), ",", ""), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("로그 수가 숫자가 아니다: %s", truncate(AsStr(v), 100))
	}
	return n, nil
}

func (s *Logs) count(ctx context.Context, path string) (int64, error) {
	v, err := s.call(ctx, "GET", path, nil)
	if err != nil {
		return 0, err
	}
	return LogCount(v)
}

func (s *Logs) TotalCount(ctx context.Context) (int64, error) {
	return s.count(ctx, "/logs/count/total")
}

func (s *Logs) RecentCount(ctx context.Context) (int64, error) {
	return s.count(ctx, "/logs/count/recent")
}

// Aggregation 은 `log_name`(로그 유형별) 또는 `server`(서버별) 로그 수다. 대상 기간은 문서에 없고
// total 과 같은 범위가 아니라 합이 맞지 않는다.
func (s *Logs) Aggregation(ctx context.Context, by string) (map[string]any, error) {
	d, err := s.callObj(ctx, "GET", "/logs/count/aggregation?type="+encodeURIComponent(by), nil)
	if err != nil {
		return nil, err
	}
	chart := Obj(d, "chartData")
	if chart == nil {
		chart = map[string]any{}
	}
	return chart, nil
}

// LogSearch 는 검색 요청 바디다. 시각은 ms 를 **문자열**로 보낸다. logTypes 는 쉼표로 여럿을 줄 수
// 있고 대소문자를 가리지 않는다(실호출 확인).
type LogSearch struct {
	TimestampFrom string `json:"timestampFrom"`
	TimestampTo   string `json:"timestampTo"`
	Keyword       string `json:"keyword,omitempty"`
	LogTypes      string `json:"logTypes,omitempty"`
	Interval      string `json:"interval,omitempty"`
	PageNo        int    `json:"pageNo"`
	PageSize      int    `json:"pageSize"`
}

func NewLogSearch(start, end time.Time, keyword, logTypes string) LogSearch {
	return LogSearch{
		TimestampFrom: strconv.FormatInt(start.UnixMilli(), 10),
		TimestampTo:   strconv.FormatInt(end.UnixMilli(), 10),
		Keyword:       keyword,
		LogTypes:      logTypes,
	}
}

func (s *Logs) Search(ctx context.Context, q LogSearch) (map[string]any, error) {
	return s.callObj(ctx, "POST", "/logs/search", q)
}

// SearchLatest 는 최신순으로 limit 건까지 페이지를 넘긴다. total 은 조건에 걸린 전체 건수다.
// 종료 판정은 isPaged 다 — totalCount 로 판정하면 1만 건 상한을 넘는 조회에서 끝나지 않는다.
func (s *Logs) SearchLatest(ctx context.Context, q LogSearch, limit int) (total int64, logs []map[string]any, err error) {
	logs = []map[string]any{}
	q.PageSize = LogsPageSize
	for q.PageNo = 1; len(logs) < limit && q.PageNo <= LogsMaxPages; q.PageNo++ {
		r, err := s.Search(ctx, q)
		if err != nil {
			return 0, nil, err
		}
		total = int64(Num(r, "totalCount"))
		batch := Objs(r, "searchResult")
		logs = append(logs, batch...)
		if len(batch) == 0 || !Bool(r, "isPaged") {
			break
		}
	}
	return total, logs[:min(len(logs), limit)], nil
}

// interval 은 Elasticsearch fixed_interval 로 그대로 넘어간다 — `1w` 는 서버가 파싱 실패로 거부한다.
var logsIntervalPattern = regexp.MustCompile(`^\d+(ms|s|m|h|d)$`)

func CheckLogsInterval(iv string) error {
	if !logsIntervalPattern.MatchString(iv) {
		return fmt.Errorf("interval 은 30m·1h·1d 형식이어야 한다: '%s'", iv)
	}
	return nil
}
