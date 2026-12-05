// apicheck — 커밋된 API 커버리지 대조표(docs/api-coverage/)를 오프라인으로 집계한다.
//
//	go run ./tools/apicheck report
//
// 파일 포맷과 분류 기준은 docs/api-coverage/README.md 를 본다.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const dataDir = "docs/api-coverage"

func main() {
	if len(os.Args) != 2 || os.Args[1] != "report" {
		usage()
		os.Exit(1)
	}
	if err := report(); err != nil {
		fmt.Fprintf(os.Stderr, "apicheck: %s\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, "사용법: apicheck report\n\n"+
		"  report  커밋된 services.tsv / coverage.tsv 를 읽어 서비스별 커버리지를 집계한다 (네트워크 없음)\n")
}

type coverage struct {
	Service string
	Status  string // implemented | partial | not-implemented | out-of-scope | unclassified
	Command string
	Note    string
}

func readTSV(name string) ([][]string, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, name))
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

func loadServiceNames() ([]string, error) {
	rows, err := readTSV("services.tsv")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if len(r) < 3 || r[0] == "" {
			continue
		}
		out = append(out, r[0])
	}
	return out, nil
}

func loadCoverage() ([]coverage, error) {
	rows, err := readTSV("coverage.tsv")
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]coverage, 0, len(rows))
	for _, r := range rows {
		if len(r) < 3 {
			continue
		}
		c := coverage{Service: r[1], Status: r[2]}
		if len(r) > 3 {
			c.Command = r[3]
		}
		if len(r) > 4 {
			c.Note = r[4]
		}
		out = append(out, c)
	}
	return out, nil
}

func report() error {
	services, err := loadServiceNames()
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
			if c.Service != svc {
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
		fmt.Printf("  %-12s %7d %6d %9d %6d %13d\n", svc, endpoints,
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
	return nil
}
