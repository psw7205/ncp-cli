package cmd

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newLogs(app *App) *cobra.Command {
	logs := func() *api.Logs { return api.NewLogs(app.client, app.region) }

	return service("logs", "Cloud Log Analytics — 로그 수·종류별 집계·시간대 분포·검색",
		leaf(spec{line: "logs summary", describe: "전체·최근 로그 수와 로그 유형별·서버별 집계", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				svc := logs()
				var res logsSummary
				var err error
				if res.Total, err = svc.TotalCount(c.Context()); err != nil {
					return err
				}
				if res.Recent, err = svc.RecentCount(c.Context()); err != nil {
					return err
				}
				if res.ByType, err = svc.Aggregation(c.Context(), "log_name"); err != nil {
					return err
				}
				if res.ByServer, err = svc.Aggregation(c.Context(), "server"); err != nil {
					return err
				}
				return app.emit(c, res, func(w io.Writer) { renderLogsSummary(w, res) })
			}),

		leaf(spec{line: "logs count [from=24h] [to=] [interval=1h] [type=a,b] [q=keyword]", describe: "시간대별 로그 수 — 검색 조건을 그대로 걸 수 있다. 1d 버킷은 UTC 자정 기준", min: 0, max: -1},
			func(c *cobra.Command, args []string) error {
				opts, err := parseLogsOptions(args)
				if err != nil {
					return err
				}
				start, end, err := timeWindow(opts["from"], opts["to"], "24h", time.Now())
				if err != nil {
					return err
				}
				interval := cmp.Or(opts["interval"], "1h")
				if err := api.CheckLogsInterval(interval); err != nil {
					return err
				}
				// 기간별 로그 수 API(count/interval)는 라벨이 `MM-dd` 뿐이라 1h 버킷이 같은 라벨로 겹친다.
				// 검색 응답의 chartData 는 ms 타임스탬프를 주고 필터도 걸리므로 이쪽을 쓴다.
				q := api.NewLogSearch(start, end, opts["q"], opts["type"])
				q.Interval, q.PageNo, q.PageSize = interval, 1, 1
				r, err := logs().Search(c.Context(), q)
				if err != nil {
					return err
				}
				res := logsCount{
					From: api.ISOSeconds(start), To: api.ISOSeconds(end), Interval: interval,
					Total: r["totalCount"], Buckets: []logsBucket{},
				}
				for _, b := range api.Arr(r, "chartData") {
					pair, _ := b.([]any)
					if len(pair) < 2 {
						continue
					}
					res.Buckets = append(res.Buckets, logsBucket{Time: msISO(api.AsNum(pair[0])), Count: pair[1]})
				}
				return app.emit(c, res, func(w io.Writer) { renderLogsCount(w, res) })
			}),

		leaf(spec{line: "logs search [q=keyword] [type=a,b] [from=24h] [to=] [limit=100]", describe: "로그 검색 — 최신순, 최대 1만 건", min: 0, max: -1},
			func(c *cobra.Command, args []string) error { return runLogsSearch(logs(), app, c, args) }),
	)
}

var logsOptionKeys = []string{"q", "type", "from", "to", "interval", "limit"}

func parseLogsOptions(args []string) (map[string]string, error) {
	opts := map[string]string{}
	for _, a := range args {
		k, v, _ := strings.Cut(a, "=")
		if !strings.Contains(a, "=") || !slices.Contains(logsOptionKeys, k) {
			keys := make([]string, 0, len(logsOptionKeys))
			for _, k := range logsOptionKeys {
				keys = append(keys, k+"=")
			}
			return nil, fmt.Errorf("인자는 %s 중 하나다: '%s'", strings.Join(keys, " "), a)
		}
		opts[k] = v
	}
	return opts, nil
}

func runLogsSearch(logs *api.Logs, app *App, c *cobra.Command, args []string) error {
	opts, err := parseLogsOptions(args)
	if err != nil {
		return err
	}
	start, end, err := timeWindow(opts["from"], opts["to"], "24h", time.Now())
	if err != nil {
		return err
	}
	maxLimit := api.LogsPageSize * api.LogsMaxPages
	limit := api.LogsPageSize
	if v, ok := opts["limit"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLimit {
			return fmt.Errorf("limit 은 1~%d 정수여야 한다: '%s'", maxLimit, v)
		}
		limit = n
	}

	total, found, err := logs.SearchLatest(c.Context(), api.NewLogSearch(start, end, opts["q"], opts["type"]), limit)
	if err != nil {
		return err
	}
	res := logsSearchResult{Total: total, Logs: found}

	if err := app.emit(c, res, func(w io.Writer) { renderLogsSearch(w, res, start, end) }); err != nil {
		return err
	}
	if res.Total > int64(len(res.Logs)) {
		fmt.Fprintf(c.ErrOrStderr(), "%d건 중 최신 %d건 — limit= 를 늘리거나 기간을 좁힐 것\n", res.Total, len(res.Logs))
	}
	return nil
}

type logsSummary struct {
	Total    int64          `json:"total"`
	Recent   int64          `json:"recent"`
	ByType   map[string]any `json:"byType"`
	ByServer map[string]any `json:"byServer"`
}

type logsCount struct {
	From     string       `json:"from"`
	To       string       `json:"to"`
	Interval string       `json:"interval"`
	Total    any          `json:"total"`
	Buckets  []logsBucket `json:"buckets"`
}

type logsBucket struct {
	Time  string `json:"time"`
	Count any    `json:"count"`
}

type logsSearchResult struct {
	Total int64            `json:"total"`
	Logs  []map[string]any `json:"logs"`
}

func renderLogsSummary(w io.Writer, res logsSummary) {
	fmt.Fprintf(w, "total   %s\n", grouped(float64(res.Total), 0))
	fmt.Fprintf(w, "recent  %s\n", grouped(float64(res.Recent), 0))
	for _, by := range []struct {
		label string
		chart map[string]any
	}{{"type", res.ByType}, {"server", res.ByServer}} {
		keys := make([]string, 0, len(by.chart))
		for k := range by.chart {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			return cmp.Or(cmp.Compare(api.AsNum(by.chart[b]), api.AsNum(by.chart[a])), cmp.Compare(a, b))
		})
		for _, k := range keys {
			fmt.Fprintf(w, "%-8s%s %s\n", by.label, k, api.AsStr(by.chart[k]))
		}
	}
}

func renderLogsCount(w io.Writer, res logsCount) {
	fmt.Fprintf(w, "%s .. %s (%s) total=%s\n", res.From, res.To, res.Interval, api.AsStr(res.Total))
	for _, b := range res.Buckets {
		fmt.Fprintf(w, "%s  %s\n", b.Time, api.AsStr(b.Count))
	}
}

func renderLogsSearch(w io.Writer, res logsSearchResult, start, end time.Time) {
	if len(res.Logs) == 0 {
		fmt.Fprintf(w, "(%s .. %s 로그 없음)\n", api.ISOSeconds(start), api.ISOSeconds(end))
		return
	}
	for _, l := range res.Logs {
		ms, _ := strconv.ParseFloat(api.Str(l, "logTime"), 64)
		fmt.Fprintf(w, "%s [%s] %s %s\n",
			msISO(ms), printable(api.Str(l, "logType")), printable(api.Str(l, "servername")), printable(api.Str(l, "logDetail")))
	}
}
