package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newInsight(app *App) *cobra.Command {
	insight := func() *api.Insight { return api.NewInsight(app.client) }

	return service("insight", "Cloud Insight — 상품별 성능 지표·Top 서버·이벤트 조회",
		leaf(spec{line: "insight products", describe: "지표를 조회할 수 있는 상품과 cw_key", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				products, err := insight().Products(c.Context())
				if err != nil {
					return err
				}
				slices.SortStableFunc(products, func(a, b map[string]any) int {
					return strings.Compare(strings.ToLower(api.Str(a, "prodName")), strings.ToLower(api.Str(b, "prodName")))
				})
				return app.emit(c, products, func(w io.Writer) {
					for _, p := range products {
						fmt.Fprintf(w, "%-20s %s\n", api.Str(p, "cw_key"), api.Str(p, "prodName"))
					}
				})
			}),

		leaf(spec{line: "insight metrics <product> [filter]", describe: "상품의 metric·dimension 목록 (* 는 id dimension)", min: 0, max: 2},
			func(c *cobra.Command, args []string) error {
				product, err := insight().ResolveProduct(c.Context(), arg(args, 0))
				if err != nil {
					return err
				}
				schema, err := insight().Schema(c.Context(), product)
				if err != nil {
					return err
				}
				res := insightMetricsOf(product, schema, arg(args, 1))
				return app.emit(c, res, func(w io.Writer) { renderInsightMetrics(w, res) })
			}),

		leaf(spec{line: "insight query <product> <metric> <dim=value>... [from=24h] [to=] [interval=] [agg=AVG]", describe: "지표 시계열 — 스키마로 metric·dimension 을 검증하고, interval 은 기간에 맞춰 고른다", min: 2, max: -1},
			func(c *cobra.Command, args []string) error { return runInsightQuery(app, c, args) }),

		leaf(spec{line: "insight top [cpu|mem|fs]", describe: "VPC 서버 Top — CPU·메모리·파일시스템 사용률 순", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				by := arg(args, 0)
				if by == "" {
					by = "cpu"
				}
				servers, err := insight().Top(c.Context(), by)
				if err != nil {
					return err
				}
				return app.emit(c, servers, func(w io.Writer) { renderInsightTop(w, servers) })
			}),

		leaf(spec{line: "insight events [from] [to]", describe: "Event Rule 로 발생한 이벤트 — 기본 최근 7d", min: 0, max: 2},
			func(c *cobra.Command, args []string) error {
				start, end, err := timeWindow(arg(args, 0), arg(args, 1), "7d", time.Now())
				if err != nil {
					return err
				}
				events, err := insight().Events(c.Context(), start, end)
				if err != nil {
					return err
				}
				return app.emit(c, events, func(w io.Writer) { renderInsightEvents(w, events, start, end) })
			}),
	)
}

var insightOptionKeys = []string{"from", "to", "interval", "agg"}

// parseQueryArgs — query 의 나머지 인자는 전부 key=value 다. 예약 키 외에는 dimension 으로 읽는다.
// 값에 '=' 가 들어갈 수 있으므로 첫 '=' 에서만 자른다.
func parseQueryArgs(args []string) (opts, dims map[string]string, err error) {
	opts, dims = map[string]string{}, map[string]string{}
	for _, a := range args {
		k, v, found := strings.Cut(a, "=")
		if !found || k == "" {
			return nil, nil, fmt.Errorf("인자는 key=value 형식이어야 한다: '%s'", a)
		}
		if slices.Contains(insightOptionKeys, k) {
			opts[k] = v
		} else {
			dims[k] = v
		}
	}
	return opts, dims, nil
}

func runInsightQuery(app *App, c *cobra.Command, args []string) error {
	metric := args[1]
	opts, dims, err := parseQueryArgs(args[2:])
	if err != nil {
		return err
	}
	now := time.Now()
	start, end, err := timeWindow(opts["from"], opts["to"], "24h", now)
	if err != nil {
		return err
	}
	interval, err := api.PickInterval(start, end, opts["interval"], now)
	if err != nil {
		return err
	}
	aggregation := strings.ToUpper(opts["agg"])
	if aggregation == "" {
		aggregation = "AVG"
	}

	insight := api.NewInsight(app.client)
	product, err := insight.ResolveProduct(c.Context(), args[0])
	if err != nil {
		return err
	}
	schema, err := insight.Schema(c.Context(), product)
	if err != nil {
		return err
	}
	prodName, cwKey := api.Str(product, "prodName"), api.Str(product, "cw_key")
	field, idDims, err := api.ValidateQuery(schema, prodName, metric, dims, interval, aggregation)
	if err != nil {
		return err
	}
	// EXTENDED 지표는 인스턴스별 수집 설정이 꺼져 있으면 빈 배열이다. 원인을 미리 말해 준다.
	if api.Str(field, "metricType") == "EXTENDED" && len(idDims) > 0 {
		id := dims[idDims[0]]
		enabled, err := insight.ExtendedEnabled(c.Context(), cwKey, id)
		if err != nil {
			return err
		}
		if !enabled {
			return fmt.Errorf("%s 은 EXTENDED 지표인데 %s 의 Extended 수집이 꺼져 있다 — BASIC 지표를 쓸 것", metric, id)
		}
	}

	data, err := insight.Query(c.Context(), api.InsightQuery{
		TimeStart: start.UnixMilli(), TimeEnd: end.UnixMilli(), CwKey: cwKey, Metric: metric,
		Interval: interval, Aggregation: aggregation, Dimensions: dims,
	})
	if err != nil {
		return err
	}
	res := insightQueryResult{
		Product: prodName, CwKey: cwKey, Metric: metric, Unit: field["unit"], Interval: interval,
		Aggregation: aggregation, Dimensions: dims, From: api.ISOSeconds(start), To: api.ISOSeconds(end), Data: data,
	}
	if err := app.emit(c, res, func(w io.Writer) { renderInsightQuery(w, res) }); err != nil {
		return err
	}
	// 스키마 검증을 통과해도 dimension 값이 틀리면 빈 배열이다 — 에러가 오지 않는다.
	if len(data) == 0 {
		fmt.Fprintln(c.ErrOrStderr(), "빈 결과 — dimension 값(인스턴스 번호 등)이 맞는지 확인할 것")
	}
	return nil
}

// --json 페이로드를 CLI 가 조립하는 자리라 구조체로 필드 순서를 고정한다. unit 처럼 스키마에 없을 수
// 있는 값은 any + omitempty 로 두어 없는 필드를 만들지 않는다.
type insightQueryResult struct {
	Product     string            `json:"product"`
	CwKey       string            `json:"cw_key"`
	Metric      string            `json:"metric"`
	Unit        any               `json:"unit,omitempty"`
	Interval    string            `json:"interval"`
	Aggregation string            `json:"aggregation"`
	Dimensions  map[string]string `json:"dimensions"`
	From        string            `json:"from"`
	To          string            `json:"to"`
	Data        []any             `json:"data"`
}

type insightMetrics struct {
	Product    map[string]any     `json:"product"`
	Dimensions []insightDimension `json:"dimensions"`
	Metrics    []insightMetric    `json:"metrics"`
}

type insightDimension struct {
	Name        any  `json:"name,omitempty"`
	DataType    any  `json:"dataType,omitempty"`
	IDDimension bool `json:"idDimension"`
}

type insightMetric struct {
	Name         any `json:"name,omitempty"`
	Unit         any `json:"unit,omitempty"`
	Desc         any `json:"desc,omitempty"`
	MetricType   any `json:"metricType,omitempty"`
	Aggregations any `json:"aggregations,omitempty"`
}

func insightMetricsOf(product, schema map[string]any, filter string) insightMetrics {
	res := insightMetrics{Product: product, Dimensions: []insightDimension{}, Metrics: []insightMetric{}}
	for _, f := range api.Objs(schema, "fields") {
		if api.Bool(f, "dimension") {
			res.Dimensions = append(res.Dimensions, insightDimension{
				Name: f["name"], DataType: f["dataType"], IDDimension: api.Bool(f, "idDimension"),
			})
		}
		if !api.Bool(f, "metric") {
			continue
		}
		if filter != "" && !strings.Contains(api.Str(f, "name"), filter) && !strings.Contains(api.Str(f, "desc"), filter) {
			continue
		}
		res.Metrics = append(res.Metrics, insightMetric{
			Name: f["name"], Unit: f["unit"], Desc: f["desc"], MetricType: f["metricType"], Aggregations: f["aggregations"],
		})
	}
	return res
}

func renderInsightMetrics(w io.Writer, res insightMetrics) {
	names := make([]string, 0, len(res.Dimensions))
	for _, d := range res.Dimensions {
		n := api.AsStr(d.Name)
		if d.IDDimension {
			n += "*"
		}
		names = append(names, n)
	}
	fmt.Fprintf(w, "dimensions  %s\n", strings.Join(names, ", "))
	for _, m := range res.Metrics {
		fmt.Fprintf(w, "%-32s %-10s %-9s %s\n", api.AsStr(m.Name), api.AsStr(m.Unit), api.AsStr(m.MetricType), api.AsStr(m.Desc))
	}
}

type pointSummary struct{ min, avg, max, last float64 }

// summarize 는 null 값을 건너뛴다. 값이 하나도 없으면 false 다.
func summarize(points []any) (pointSummary, bool) {
	var values []float64
	for _, p := range points {
		pair, _ := p.([]any)
		if len(pair) < 2 || pair[1] == nil {
			continue
		}
		values = append(values, api.AsNum(pair[1]))
	}
	if len(values) == 0 {
		return pointSummary{}, false
	}
	s := pointSummary{min: values[0], max: values[0], last: values[len(values)-1]}
	sum := 0.0
	for _, v := range values {
		s.min, s.max, sum = min(s.min, v), max(s.max, v), sum+v
	}
	s.avg = sum / float64(len(values))
	return s, true
}

func renderInsightQuery(w io.Writer, res insightQueryResult) {
	unit := ""
	if u := api.AsStr(res.Unit); u != "" {
		unit = " (" + u + ")"
	}
	fmt.Fprintf(w, "%s %s%s %s/%s %s .. %s\n", res.Product, res.Metric, unit, res.Aggregation, res.Interval, res.From, res.To)
	s, ok := summarize(res.Data)
	if !ok {
		fmt.Fprintln(w, "(데이터 없음)")
		return
	}
	fmt.Fprintf(w, "points=%d min=%s avg=%s max=%s last=%s\n", len(res.Data), num(s.min), num(s.avg), num(s.max), num(s.last))
	for _, p := range res.Data {
		pair, _ := p.([]any)
		if len(pair) < 2 {
			continue
		}
		v := "null"
		if pair[1] != nil {
			v = num(api.AsNum(pair[1]))
		}
		fmt.Fprintf(w, "%s  %s\n", msISO(api.AsNum(pair[0])), v)
	}
}

func renderInsightTop(w io.Writer, servers []map[string]any) {
	if len(servers) == 0 {
		fmt.Fprintln(w, "(서버 없음)")
		return
	}
	for _, s := range servers {
		fmt.Fprintf(w, "%s instanceNo=%s cpu=%s%% mem=%s%% fs=%s%%\n",
			api.Str(s, "hostName"), api.Str(s, "instanceNo"),
			num(api.Num(s, "avg_cpu_used_rto")), num(api.Num(s, "mem_usert")), num(api.Num(s, "avg_fs_usert")))
	}
}

func renderInsightEvents(w io.Writer, events []map[string]any, start, end time.Time) {
	if len(events) == 0 {
		fmt.Fprintf(w, "(%s .. %s 이벤트 없음)\n", api.ISOSeconds(start), api.ISOSeconds(end))
		return
	}
	for _, e := range events {
		op := api.Str(e, "operatorSymbol")
		if api.At(e, "operatorSymbol") == nil {
			op = api.Str(e, "operator")
		}
		ongoing := ""
		if !api.Truthy(e, "endTime") {
			ongoing = " (진행 중)"
		}
		fmt.Fprintf(w, "%s [%s] %s %s %s %s %s %s rule=%s%s\n",
			msISO(api.Num(e, "startTime")), api.Str(e, "eventLevel"), api.Str(e, "prodName"), dash(e, "resourceName"),
			api.Str(e, "metric"), api.Str(e, "detectValue"), op, api.Str(e, "criteria"), api.Str(e, "ruleName"), ongoing)
	}
}
