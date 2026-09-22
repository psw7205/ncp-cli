// apicheck — NCP 공식 API 문서와 이 CLI 의 구현 현황을 대조한다.
//
//	go run ./tools/apicheck sync    문서를 다시 긁어 inventory/coverage 를 갱신한다 (파일 씀)
//	go run ./tools/apicheck check   갱신 없이 변경만 보고한다. 변경이 있으면 exit 1
//	go run ./tools/apicheck report  커밋된 파일만 읽어 커버리지를 집계한다 (네트워크 없음)
//
// sync/check 는 기본적으로 추적 대상 서비스(services.tsv)의 페이지만 내려받는다.
// -full 을 주면 색인의 모든 페이지를 내려받아 전수 재조사한다 (3천여 요청, 수 분).
//
// 절차와 파일 포맷은 docs/api-coverage/README.md 를 본다.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	indexURL = "https://api.ncloud-docs.com/llms.txt"
	pageURL  = "https://api.ncloud-docs.com/docs/%s.md"
	dataDir  = "docs/api-coverage"

	// 문서 사이트의 rate limit 선. 12로 올리면 429 가 쏟아진다 — 전수 수집에서 실측했다.
	concurrency = 6

	// 429 를 만났을 때의 대기. Retry-After 가 오면 그것을 따른다.
	retries      = 4
	backoffFirst = 2 * time.Second
)

func main() {
	// 플래그는 서브커맨드 **뒤에** 온다. flag.Parse() 는 첫 비플래그 인자에서 멈추므로
	// 전역 FlagSet 을 쓰면 `apicheck sync -full` 의 -full 이 조용히 무시된다.
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.Usage = usage
	full := fs.Bool("full", false, "색인의 모든 페이지를 내려받아 전수 재조사한다")
	cacheDir := fs.String("cache", "", "내려받은 원문을 둘 디렉터리 (재실행 시 재사용)")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(1)
	}

	if err := run(cmd, *full, pageCache{dir: *cacheDir}); err != nil {
		fmt.Fprintf(os.Stderr, "apicheck: %s\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, "사용법: apicheck <sync|check|report> [-full] [-cache <dir>]\n\n"+
		"  sync    문서를 다시 긁어 inventory/coverage 를 갱신한다\n"+
		"  check   갱신 없이 변경만 보고한다 (변경이 있으면 exit 1)\n"+
		"  report  커밋된 파일만 읽어 커버리지를 집계한다\n\n"+
		"  -full         색인의 모든 페이지를 내려받는다 (3천여 요청, 수 분)\n"+
		"  -cache <dir>  내려받은 원문을 캐시한다 (재실행 시 재사용)\n")
}

func run(cmd string, full bool, cache pageCache) error {
	switch cmd {
	case "sync":
		return sync_(full, cache)
	case "check":
		return check(full, cache)
	case "report":
		return report()
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

// ── 파일 ─────────────────────────────────────────────────────────────────────

type Service struct {
	Name     string
	Hosts    []string
	Patterns []string
	Note     string
}

// tracker 는 slug 가 어느 추적 서비스에 속하는지 판정한다.
//
// 엔드포인트 페이지의 소속은 문서 요청 예시의 **host** 로 판정한다. 공식 slug 는 서비스
// prefix 를 보장하지 않고(`purge-request`, `profile-listing` 은 Global Edge 인데 prefix 가
// 없다), frontmatter 의 tags 는 Global Edge 20개 페이지 중 5개에만 있다. host 는 API 의
// 실제 정체라 셋 중 유일하게 믿을 수 있다.
//
// 두 가지 예외를 slug prefix 로 처리한다.
//
//   - VPC 는 전용 host 가 없어 공통 API host(`ncloud.apigw.ntruss.com`)를 Server·ACG 등
//     수백 개 페이지와 공유한다. host 가 맞아도 slug 로 좁혀야 한다.
//   - 개요·릴리스노트·데이터타입 페이지에는 요청 예시가 없어 host 를 알 수 없다.
//
// 그래서 규칙은 이렇다: host 를 아는 페이지는 host 가 맞고 slug 제약(있으면)도 맞아야 하고,
// host 를 모르는 페이지는 slug 제약으로만 판정한다.
type tracker struct {
	services []Service
	host     map[string]string // slug → host (신선한 수집분 ∪ 커밋된 inventory)
}

func newTracker(services []Service, sources ...map[string]Page) tracker {
	t := tracker{services: services, host: map[string]string{}}
	for _, src := range sources {
		for slug, p := range src {
			if p.Host != "" {
				t.host[slug] = p.Host
			}
		}
	}
	return t
}

// service 는 slug 가 속한 추적 서비스 이름을 준다. 추적 대상이 아니면 빈 문자열이다.
func (t tracker) service(slug string) string {
	host := t.host[slug]
	for _, s := range t.services {
		slugOK := len(s.Patterns) == 0 || hasAnyPrefix(slug, s.Patterns)
		if host == "" {
			// 요청 예시가 없는 페이지 — slug 제약이 유일한 근거다.
			if len(s.Patterns) > 0 && slugOK {
				return s.Name
			}
			continue
		}
		if hasAnySubstring(host, s.Hosts) && slugOK {
			return s.Name
		}
	}
	return ""
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func hasAnySubstring(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func (t tracker) tracked(slug string) bool { return t.service(slug) != "" }

type Coverage struct {
	Service string
	Status  string // implemented | partial | not-implemented | out-of-scope | unclassified
	Command string
	Note    string
}

func path(name string) string { return filepath.Join(dataDir, name) }

func readTSV(name string) ([][]string, error) {
	b, err := os.ReadFile(path(name))
	if err != nil {
		return nil, err
	}
	var rows [][]string
	for _, line := range strings.Split(string(b), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rows = append(rows, strings.Split(line, "\t"))
	}
	if len(rows) > 0 {
		rows = rows[1:] // 헤더
	}
	return rows, nil
}

func writeTSV(name string, header []string, rows [][]string) error {
	var b strings.Builder
	b.WriteString(strings.Join(header, "\t") + "\n")
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			// 탭·개행이 섞이면 열이 밀린다. 문서 본문에서 온 문자열이라 방어한다.
			cells[i] = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(c)
		}
		b.WriteString(strings.Join(cells, "\t") + "\n")
	}
	return os.WriteFile(path(name), []byte(b.String()), 0o644)
}

func loadServices() ([]Service, error) {
	rows, err := readTSV("services.tsv")
	if err != nil {
		return nil, err
	}
	split := func(v string) []string {
		var out []string
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	out := make([]Service, 0, len(rows))
	for _, r := range rows {
		if len(r) < 3 {
			continue
		}
		svc := Service{Name: r[0], Hosts: split(r[1]), Patterns: split(r[2])}
		if len(r) > 3 {
			svc.Note = r[3]
		}
		out = append(out, svc)
	}
	return out, nil
}

func loadInventory() (map[string]Page, error) {
	rows, err := readTSV("inventory.tsv")
	if err != nil {
		return nil, err
	}
	out := make(map[string]Page, len(rows))
	for _, r := range rows {
		if len(r) < 5 {
			continue
		}
		out[r[0]] = Page{Slug: r[0], Kind: r[1], Service: r[2], Host: r[3], Digest: r[4]}
	}
	return out, nil
}

func loadCoverage() (map[string]Coverage, error) {
	rows, err := readTSV("coverage.tsv")
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]Coverage{}, nil
		}
		return nil, err
	}
	out := make(map[string]Coverage, len(rows))
	for _, r := range rows {
		if len(r) < 3 {
			continue
		}
		c := Coverage{Service: r[1], Status: r[2]}
		if len(r) > 3 {
			c.Command = r[3]
		}
		if len(r) > 4 {
			c.Note = r[4]
		}
		out[r[0]] = c
	}
	return out, nil
}

// inventory.tsv 는 **커밋하지 않는다** (.gitignore). 변경 감지 기준선은 유지보수자의 로컬
// 산출물이고, 공식 문서에서 가져온 제목·URI 를 재배포하지 않기 위해 지문만 남긴다.
// 원문이 필요하면 `sync -full -cache <dir>` 의 캐시에서 본다.
var inventoryHeader = []string{"slug", "kind", "service", "host", "digest"}

// coverage.tsv 는 커밋한다. slug 와 우리가 매긴 분류·메모뿐이라 문서 텍스트가 없다.
var coverageHeader = []string{"slug", "service", "status", "command", "note"}

// digestOf 는 페이지 계약의 64비트 지문이다. 제목·메서드·URI·host 중 무엇이든 바뀌면 달라진다.
func digestOf(p Page) string {
	sum := sha256.Sum256([]byte(describe(p)))
	return hex.EncodeToString(sum[:8])
}

// docURL 은 slug 의 원문 주소다. 지문만 들고 있으므로 무엇이 바뀌었는지는 원문에서 본다.
func docURL(slug string) string { return fmt.Sprintf(pageURL, slug) }

// ── 수집 ─────────────────────────────────────────────────────────────────────

var client = &http.Client{Timeout: 30 * time.Second}

// get 은 429·5xx 를 지수 백오프로 다시 시도한다. 전수 수집은 3천여 요청이라 한 페이지의
// 일시적 실패가 전체를 버리게 만들면 안 된다.
func get(url string) (string, error) {
	var lastErr error
	backoff := backoffFirst
	for attempt := range retries {
		if attempt > 0 {
			time.Sleep(backoff)
			backoff *= 2
		}
		res, err := client.Get(url)
		if err != nil {
			lastErr = err
			continue
		}
		body, err := io.ReadAll(res.Body)
		retryAfter := res.Header.Get("Retry-After")
		status := res.StatusCode
		res.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		switch {
		case status == http.StatusOK:
			return string(body), nil
		case status == http.StatusTooManyRequests:
			lastErr = fmt.Errorf("HTTP 429")
			if d, perr := time.ParseDuration(retryAfter + "s"); perr == nil && d > 0 && d < time.Minute {
				backoff = d
			}
		case status >= 500:
			lastErr = fmt.Errorf("HTTP %d", status)
		default:
			// 4xx 는 다시 시도해도 같다 — slug 가 사라졌거나 오타다.
			return "", fmt.Errorf("HTTP %d", status)
		}
	}
	return "", lastErr
}

// pageCache 는 내려받은 원문을 디스크에 둔다. 3천여 페이지 수집 중 한 번 끊겨도 처음부터
// 다시 긁지 않는다. 캐시는 추적 대상 밖이며(-cache 로 경로를 준다) 비워도 결과가 같다.
type pageCache struct{ dir string }

func (c pageCache) get(slug string) (string, bool) {
	if c.dir == "" {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(c.dir, slug+".md"))
	if err != nil || len(b) == 0 {
		return "", false
	}
	return string(b), true
}

func (c pageCache) put(slug, body string) {
	if c.dir == "" {
		return
	}
	_ = os.MkdirAll(c.dir, 0o755)
	_ = os.WriteFile(filepath.Join(c.dir, slug+".md"), []byte(body), 0o644)
}

func fetchIndex() (map[string]string, error) {
	body, err := get(indexURL)
	if err != nil {
		return nil, fmt.Errorf("색인을 가져올 수 없다: %w", err)
	}
	index := ParseIndex(body)
	if len(index) == 0 {
		return nil, errors.New("색인에서 링크를 찾지 못했다 — llms.txt 형식이 바뀌었는지 확인할 것")
	}
	return index, nil
}

func fetchPages(slugs []string, cache pageCache) (map[string]Page, []string) {
	var (
		mu     sync.Mutex
		pages  = make(map[string]Page, len(slugs))
		failed []string
		wg     sync.WaitGroup
		sem    = make(chan struct{}, concurrency)
		done   int
	)
	for _, slug := range slugs {
		wg.Add(1)
		go func(slug string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			body, cached := cache.get(slug)
			var err error
			if !cached {
				if body, err = get(fmt.Sprintf(pageURL, slug)); err == nil {
					cache.put(slug, body)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			done++
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s (%v)", slug, err))
			} else {
				pages[slug] = ParsePage(slug, body)
			}
			if done%200 == 0 || done == len(slugs) {
				fmt.Fprintf(os.Stderr, "  %d/%d 수집\n", done, len(slugs))
			}
		}(slug)
	}
	wg.Wait()
	sort.Strings(failed)
	return pages, failed
}

// selectSlugs 는 내려받을 페이지를 고른다. 추적 서비스의 페이지와, 색인에 새로 생겨 host 를
// 아직 모르는 페이지를 함께 담는다 — 후자를 빼면 새로 추가된 API 가 영원히 미분류로 남는다.
func selectSlugs(index map[string]string, known map[string]Page, tr tracker) []string {
	var out []string
	for slug := range index {
		if _, seen := known[slug]; !seen || tr.tracked(slug) {
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out
}

// ── 변경 판정 ────────────────────────────────────────────────────────────────

type Delta struct {
	AddedPages   []string // 색인에 새로 생긴 slug
	RemovedPages []string // 색인에서 사라진 slug
	Changed      []string // 추적 서비스에서 제목·메서드·URI·host 가 바뀐 slug
	Unclassified []string // 추적 서비스의 엔드포인트인데 coverage 에 분류가 없는 slug
	Orphaned     []string // coverage 에 있는데 문서에 없는 slug
}

func (d Delta) empty() bool {
	return len(d.AddedPages) == 0 && len(d.RemovedPages) == 0 && len(d.Changed) == 0 &&
		len(d.Unclassified) == 0 && len(d.Orphaned) == 0
}

func describe(p Page) string {
	return strings.Join([]string{p.Kind, p.Tags, p.Title, p.Method, p.URI, p.Host}, " | ")
}

type snapshot struct {
	index  map[string]string // slug → 색인 제목
	pages  map[string]Page   // 이번에 내려받아 파싱한 페이지
	oldInv map[string]Page   // 커밋된 inventory
	cov    map[string]Coverage
	tr     tracker
}

func collect(full bool, cache pageCache) (*snapshot, error) {
	services, err := loadServices()
	if err != nil {
		return nil, err
	}
	oldInv, err := loadInventory()
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	cov, err := loadCoverage()
	if err != nil {
		return nil, err
	}

	fmt.Fprintln(os.Stderr, "색인 수집 중…")
	index, err := fetchIndex()
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "색인 %d 페이지\n", len(index))

	var slugs []string
	if full {
		for slug := range index {
			slugs = append(slugs, slug)
		}
		sort.Strings(slugs)
	} else {
		slugs = selectSlugs(index, oldInv, newTracker(services, oldInv))
	}
	fmt.Fprintf(os.Stderr, "%d 페이지 내려받는 중 (concurrency %d)…\n", len(slugs), concurrency)

	pages, failed := fetchPages(slugs, cache)
	if len(failed) > 0 {
		fmt.Fprintf(os.Stderr, "\n실패 %d건:\n", len(failed))
		for _, f := range failed {
			fmt.Fprintf(os.Stderr, "  %s\n", f)
		}
		return nil, fmt.Errorf("%d 페이지를 가져오지 못했다 — 부분 결과로 갱신하지 않는다", len(failed))
	}
	return &snapshot{index: index, pages: pages, oldInv: oldInv, cov: cov,
		tr: newTracker(services, oldInv, pages)}, nil
}

func diff(s *snapshot) Delta {
	index, pages, oldInv, cov := s.index, s.pages, s.oldInv, s.cov
	var d Delta
	for slug := range index {
		if _, ok := oldInv[slug]; !ok {
			d.AddedPages = append(d.AddedPages, slug)
		}
	}
	for slug := range oldInv {
		if _, ok := index[slug]; !ok {
			d.RemovedPages = append(d.RemovedPages, slug)
		}
	}
	for slug, p := range pages {
		// 지문만 들고 있으므로 무엇이 어떻게 바뀌었는지는 원문에서 확인한다.
		if old, ok := oldInv[slug]; ok && old.Digest != "" && old.Digest != digestOf(p) {
			d.Changed = append(d.Changed, fmt.Sprintf("%s  %s → %s\n      %s",
				slug, old.Digest, digestOf(p), docURL(slug)))
		}
	}

	for slug, p := range pages {
		if p.Kind == "endpoint" && s.tr.tracked(slug) {
			if c, ok := cov[slug]; !ok || c.Status == "" || c.Status == "unclassified" {
				d.Unclassified = append(d.Unclassified, slug)
			}
		}
	}
	for slug := range cov {
		if _, ok := index[slug]; !ok {
			d.Orphaned = append(d.Orphaned, slug)
		}
	}

	for _, l := range [][]string{d.AddedPages, d.RemovedPages, d.Changed, d.Unclassified, d.Orphaned} {
		sort.Strings(l)
	}
	return d
}

// withURLs 는 slug 목록에 원문 주소를 붙인다 — 사람이 바로 열어 볼 수 있게.
func withURLs(slugs []string) []string {
	out := make([]string, 0, len(slugs))
	for _, s := range slugs {
		out = append(out, fmt.Sprintf("%-52s %s", s, docURL(s)))
	}
	return out
}

func printDelta(d Delta) {
	section := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Printf("\n%s (%d)\n", title, len(items))
		for _, s := range items {
			fmt.Printf("    %s\n", s)
		}
	}
	section("문서에 새로 생긴 페이지", withURLs(d.AddedPages))
	section("문서에서 사라진 페이지", d.RemovedPages)
	section("엔드포인트 계약이 바뀐 페이지", d.Changed)
	section("분류가 필요한 추적 서비스 엔드포인트", withURLs(d.Unclassified))
	section("coverage 에만 남은 slug (문서에 없음)", d.Orphaned)
	if d.empty() {
		fmt.Println("변경 없음.")
	}
}

// ── 커맨드 ───────────────────────────────────────────────────────────────────

func sync_(full bool, cache pageCache) error {
	snap, err := collect(full, cache)
	if err != nil {
		return err
	}
	printDelta(diff(snap))

	// 전수 수집이 아니면 추적 대상과 신규 페이지만 새로 파싱했으므로, 나머지는 기존 기준선의
	// 지문을 유지한다. 색인에서 사라진 페이지는 떨어뜨린다.
	merged := make(map[string]Page, len(snap.index))
	for slug := range snap.index {
		if p, ok := snap.pages[slug]; ok {
			p.Digest = digestOf(p)
			merged[slug] = p
		} else if old, ok := snap.oldInv[slug]; ok {
			merged[slug] = old
		} else {
			merged[slug] = Page{Slug: slug, Kind: "unfetched"}
		}
	}

	tr := newTracker(snap.tr.services, merged)
	for slug, p := range merged {
		p.Service = tr.service(slug)
		merged[slug] = p
	}

	invRows := make([][]string, 0, len(merged))
	for _, slug := range sortedKeys(merged) {
		p := merged[slug]
		invRows = append(invRows, []string{p.Slug, p.Kind, p.Service, p.Host, p.Digest})
	}
	if err := writeTSV("inventory.tsv", inventoryHeader, invRows); err != nil {
		return err
	}

	// coverage 는 추적 서비스의 엔드포인트만 담는다. 사람이 채운 열(status/command/note)은
	// slug 를 키로 보존하고, 새 엔드포인트는 unclassified 로 들어온다.
	var covRows [][]string
	for _, slug := range sortedKeys(merged) {
		p := merged[slug]
		if p.Kind != "endpoint" || p.Service == "" {
			continue
		}
		c, ok := snap.cov[slug]
		if !ok || c.Status == "" {
			c = Coverage{Status: "unclassified"}
		}
		covRows = append(covRows, []string{slug, p.Service, c.Status, c.Command, c.Note})
	}
	if err := writeTSV("coverage.tsv", coverageHeader, covRows); err != nil {
		return err
	}

	fmt.Printf("\ninventory.tsv %d행(로컬 기준선), coverage.tsv %d행 갱신\n", len(invRows), len(covRows))
	return nil
}

func check(full bool, cache pageCache) error {
	snap, err := collect(full, cache)
	if err != nil {
		return err
	}
	d := diff(snap)
	printDelta(d)
	if !d.empty() {
		return errors.New("문서와 커밋된 대조표가 어긋난다 — `apicheck sync` 로 갱신하고 리뷰할 것")
	}
	return nil
}

func report() error {
	services, err := loadServices()
	if err != nil {
		return err
	}
	cov, err := loadCoverage()
	if err != nil {
		return err
	}

	fmt.Println("추적 서비스 커버리지")
	fmt.Printf("  %-12s %7s %6s %9s %6s %13s\n",
		"service", "endpts", "impl", "not-impl", "oos", "unclassified")
	statuses := []string{"implemented", "partial", "not-implemented", "out-of-scope", "unclassified"}
	totals := map[string]int{}
	var totalEndpoints int
	for _, svc := range services {
		count := map[string]int{}
		var endpoints int
		for _, c := range cov {
			if c.Service != svc.Name {
				continue
			}
			endpoints++
			st := c.Status
			if st == "" {
				st = "unclassified"
			}
			count[st]++
			totals[st]++
		}
		totalEndpoints += endpoints
		fmt.Printf("  %-12s %7d %6d %9d %6d %13d\n", svc.Name, endpoints,
			count["implemented"]+count["partial"], count["not-implemented"],
			count["out-of-scope"], count["unclassified"])
	}
	fmt.Printf("  %-12s %7d", "합계", totalEndpoints)
	for _, st := range statuses {
		if totals[st] > 0 {
			fmt.Printf("  %s=%d", st, totals[st])
		}
	}
	fmt.Println()

	// 문서 전체 규모와 미추적 host 는 로컬 기준선에서만 나온다 — 커밋되지 않는 파일이다.
	inv, err := loadInventory()
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Printf("\n로컬 기준선(%s)이 없어 문서 전체 규모는 생략한다.\n", path("inventory.tsv"))
			fmt.Println("  만들기: go run ./tools/apicheck sync -full -cache /tmp/ncp-md")
			return nil
		}
		return err
	}

	fmt.Printf("\n색인 %d 페이지 (엔드포인트 %d, 설명 문서 %d, 미수집 %d)\n",
		len(inv), countKind(inv, "endpoint"), countKind(inv, "doc"), countKind(inv, "unfetched"))

	// 추적하지 않는 API 는 host 로 묶어 규모만 보여준다 — 다음에 무엇을 붙일 수 있는지
	// 고르는 자료다. host 가 API 의 실제 정체라 slug·태그보다 이 축이 쓸모 있다.
	fmt.Println("\n추적하지 않는 host 별 엔드포인트 수")
	byHost := map[string]int{}
	for _, p := range inv {
		if p.Kind != "endpoint" || p.Service != "" {
			continue
		}
		host := p.Host
		if host == "" {
			host = "(요청 예시에 host 없음)"
		}
		byHost[host]++
	}
	hosts := sortedKeys(byHost)
	sort.SliceStable(hosts, func(i, j int) bool { return byHost[hosts[i]] > byHost[hosts[j]] })
	for i, h := range hosts {
		if i == 30 {
			fmt.Printf("  … 그 외 host %d개\n", len(hosts)-30)
			break
		}
		fmt.Printf("  %5d  %s\n", byHost[h], h)
	}

	if n := countKind(inv, "unfetched"); n > 0 {
		fmt.Printf("\n주의: %d 페이지가 아직 내려받지 않은 상태다 — `apicheck sync -full` 로 전수 수집할 것\n", n)
	}
	return nil
}

func countKind(inv map[string]Page, kind string) int {
	var n int
	for _, p := range inv {
		if p.Kind == kind {
			n++
		}
	}
	return n
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
