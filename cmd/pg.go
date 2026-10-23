package cmd

import (
	"context"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newPG(app *App) *cobra.Command {
	pg := func() *api.PG { return api.NewPG(app.client, app.region) }

	// ref 를 받는 커맨드는 min 0 이다. 인자가 없을 때의 메시지는 ResolveInstance 가 낸다.
	resolved := func(c *cobra.Command, args []string) (map[string]any, error) {
		return pg().ResolveInstance(c.Context(), arg(args, 0))
	}

	// perInstance 는 인스턴스 하나에 딸린 목록 조회다 — 이름 해석 후 instanceNo 로 부른다.
	perInstance := func(fetch func(*api.PG, context.Context, string) ([]map[string]any, error),
		render func(io.Writer, []map[string]any)) runFunc {
		return func(c *cobra.Command, args []string) error {
			inst, err := resolved(c, args)
			if err != nil {
				return err
			}
			items, err := fetch(pg(), c.Context(), api.Str(inst, "cloudPostgresqlInstanceNo"))
			if err != nil {
				return err
			}
			return app.emit(c, items, func(w io.Writer) { render(w, items) })
		}
	}

	return service("pg", "Cloud DB for PostgreSQL — 인스턴스·백업·DB·사용자 조회, 삭제",
		leaf(spec{line: "pg list", describe: "인스턴스 목록", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				items, err := pg().Instances(c.Context())
				if err != nil {
					return err
				}
				return app.emit(c, items, func(w io.Writer) { renderPGList(w, items, app.region) })
			}),

		leaf(spec{line: "pg get <name|instanceNo>", describe: "인스턴스 상세 — 서버별 역할·존·스토리지, 백업 설정, ACG", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				inst, err := resolved(c, args)
				if err != nil {
					return err
				}
				return app.emit(c, inst, func(w io.Writer) { renderPGInstance(w, inst) })
			}),

		// getCloudPostgresqlBackupList 는 인스턴스 번호를 받지 않는다 — 인자가 없으면 인스턴스별
		// 요약, 있으면 그 인스턴스의 백업 파일 목록(getCloudPostgresqlBackupDetailList)이다.
		leaf(spec{line: "pg backups [name|instanceNo]", describe: "인스턴스별 백업 요약, 인스턴스를 주면 백업 파일 목록", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				if len(args) == 0 {
					items, err := pg().Backups(c.Context())
					if err != nil {
						return err
					}
					return app.emit(c, items, func(w io.Writer) { renderPGBackups(w, items) })
				}
				return perInstance((*api.PG).BackupFiles, renderPGBackupFiles)(c, args)
			}),

		leaf(spec{line: "pg databases <name|instanceNo>", describe: "데이터베이스 목록", min: 0, max: 1},
			perInstance((*api.PG).Databases, renderPGDatabases)),

		leaf(spec{line: "pg users <name|instanceNo>", describe: "DB 사용자 목록 — 접근 CIDR·replication 권한", min: 0, max: 1},
			perInstance((*api.PG).Users, renderPGUsers)),

		leaf(spec{line: "pg versions", describe: "생성할 수 있는 엔진 버전 — 이미지 상품 코드", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				items, err := pg().ImageProducts(c.Context())
				if err != nil {
					return err
				}
				return app.emit(c, items, func(w io.Writer) { renderPGVersions(w, items) })
			}),

		leaf(spec{line: "pg specs <imageProductCode>", describe: "이미지(엔진 버전)에 쓸 수 있는 서버 스펙", min: 1, max: 1},
			func(c *cobra.Command, args []string) error {
				items, err := pg().Products(c.Context(), args[0])
				if err != nil {
					return err
				}
				return app.emit(c, items, func(w io.Writer) { renderPGSpecs(w, items) })
			}),

		leaf(spec{line: "pg rm <name|instanceNo>", describe: "인스턴스 삭제 — 되돌릴 수 없다. 반납 보호 중이면 거부된다(해제는 콘솔에서만)", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				inst, err := resolved(c, args)
				if err != nil {
					return err
				}
				res := pgDeleteResult{
					InstanceNo:  api.Str(inst, "cloudPostgresqlInstanceNo"),
					ServiceName: api.Str(inst, "cloudPostgresqlServiceName"),
					Deleted:     true,
				}
				if err := pg().Delete(c.Context(), res.InstanceNo); err != nil {
					return err
				}
				return app.emit(c, res, func(w io.Writer) {
					fmt.Fprintf(w, "%s 삭제 요청됨 instanceNo=%s\n", res.ServiceName, res.InstanceNo)
				})
			}),
	)
}

type pgDeleteResult struct {
	InstanceNo  string `json:"cloudPostgresqlInstanceNo"`
	ServiceName string `json:"cloudPostgresqlServiceName"`
	Deleted     bool   `json:"deleted"`
}

func renderPGList(w io.Writer, items []map[string]any, region string) {
	if len(items) == 0 {
		fmt.Fprintf(w, "(region %s 에 PostgreSQL 인스턴스 없음)\n", region)
		return
	}
	for _, i := range items {
		// 목록 원소에는 엔진 버전이 없다 — 상세 조회에만 온다.
		fmt.Fprintf(w, "%s [%s] ha=%s multiZone=%s servers=%d instanceNo=%s\n",
			api.Str(i, "cloudPostgresqlServiceName"), api.Str(i, "cloudPostgresqlInstanceStatusName"),
			yn(api.Bool(i, "isHa")), yn(api.Bool(i, "isMultiZone")),
			len(api.Objs(i, "cloudPostgresqlServerInstanceList")), api.Str(i, "cloudPostgresqlInstanceNo"))
	}
}

func renderPGInstance(w io.Writer, i map[string]any) {
	r := rows{w: w, width: 14}
	backup := "N"
	if api.Bool(i, "isBackup") {
		backup = fmt.Sprintf("Y retention=%sd time=%s", api.Str(i, "backupFileRetentionPeriod"), dash(i, "backupTime"))
	}

	r.put("name", api.Str(i, "cloudPostgresqlServiceName"))
	r.put("instanceNo", api.Str(i, "cloudPostgresqlInstanceNo"))
	r.putf("status", "%s (op %s)", api.Str(i, "cloudPostgresqlInstanceStatusName"), api.Str(i, "cloudPostgresqlInstanceOperation", "code"))
	r.put("engine", dash(i, "engineVersion"))
	r.put("image", dash(i, "cloudPostgresqlImageProductCode"))
	r.put("generation", dash(i, "generationCode"))
	r.put("port", dash(i, "cloudPostgresqlPort"))
	r.putf("ha", "%s multiZone=%s", yn(api.Bool(i, "isHa")), yn(api.Bool(i, "isMultiZone")))
	r.put("backup", backup)
	r.put("acg", joinOrDash(api.StrList(i, "accessControlGroupNoList")))
	r.put("created", api.Str(i, "createDate"))
	for _, cfg := range api.StrList(i, "cloudPostgresqlConfigList") {
		r.put("config", cfg)
	}
	for _, s := range api.Objs(i, "cloudPostgresqlServerInstanceList") {
		r.putf("server", "%s %s [%s] zone=%s %s",
			api.Str(s, "cloudPostgresqlServerRole", "codeName"), api.Str(s, "cloudPostgresqlServerName"),
			api.Str(s, "cloudPostgresqlServerInstanceStatusName"), api.Str(s, "zoneCode"), dash(s, "privateDomain"))
		fmt.Fprintf(w, "%*s  spec=%s vcpu=%s mem=%s storage=%s/%s encrypted=%s serverNo=%s\n", r.width, "",
			dash(s, "cloudPostgresqlProductCode"), api.Str(s, "cpuCount"), size(s, "memorySize"),
			size(s, "usedDataStorageSize"), size(s, "dataStorageSize"),
			yn(api.Bool(s, "isStorageEncryption")), api.Str(s, "cloudPostgresqlServerInstanceNo"))
	}
}

func renderPGBackups(w io.Writer, items []map[string]any) {
	if len(items) == 0 {
		fmt.Fprintln(w, "(백업 없음)")
		return
	}
	for _, b := range items {
		fmt.Fprintf(w, "%s %s retention=%sd files=%s size=%s last=%s instanceNo=%s\n",
			api.Str(b, "cloudPostgresqlServiceName"), api.Str(b, "backupType"), api.Str(b, "backupRetention"),
			api.Str(b, "backupFileStorageCount"), size(b, "backupSize"), dash(b, "lastBackupDate"),
			api.Str(b, "cloudPostgresqlInstanceNo"))
	}
}

func renderPGBackupFiles(w io.Writer, items []map[string]any) {
	if len(items) == 0 {
		fmt.Fprintln(w, "(백업 파일 없음)")
		return
	}
	for _, b := range items {
		fmt.Fprintf(w, "%s %s..%s size=%s wal=%s\n",
			api.Str(b, "fileName"), api.Str(b, "startTime"), api.Str(b, "endTime"),
			size(b, "backupSize"), size(b, "archivedWalFileSize"))
	}
}

func renderPGDatabases(w io.Writer, items []map[string]any) {
	if len(items) == 0 {
		fmt.Fprintln(w, "(데이터베이스 없음)")
		return
	}
	for _, d := range items {
		fmt.Fprintf(w, "%s owner=%s\n", api.Str(d, "databaseName"), api.Str(d, "owner"))
	}
}

func renderPGUsers(w io.Writer, items []map[string]any) {
	if len(items) == 0 {
		fmt.Fprintln(w, "(사용자 없음)")
		return
	}
	for _, u := range items {
		fmt.Fprintf(w, "%s cidr=%s replication=%s\n",
			api.Str(u, "userName"), api.Str(u, "clientCidr"), yn(api.Bool(u, "isReplicationRole")))
	}
}

// 이미지 상품 코드는 엔진 버전마다 같은 값이 반복된다. 버전은 문서의 Product 타입에 없는
// engineVersionCode 로 온다.
func renderPGVersions(w io.Writer, items []map[string]any) {
	for _, p := range items {
		fmt.Fprintf(w, "%-8s %s %s  %s\n", api.Str(p, "engineVersionCode"), api.Str(p, "generationCode"),
			api.Str(p, "productCode"), api.Str(p, "productDescription"))
	}
}

func renderPGSpecs(w io.Writer, items []map[string]any) {
	for _, p := range items {
		fmt.Fprintf(w, "%s  %s vcpu=%s mem=%s\n",
			api.Str(p, "productCode"), api.Str(p, "productType", "code"), api.Str(p, "cpuCount"), size(p, "memorySize"))
	}
}

// size 는 바이트 필드를 GB·MB·KB 중 1 이상이 되는 가장 큰 단위로 낸다. 누락·null 은 '-' 다.
func size(m map[string]any, path ...string) string {
	n, err := strconv.ParseFloat(api.Str(m, path...), 64)
	if err != nil {
		return "-"
	}
	for _, u := range []struct {
		name string
		div  float64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}} {
		if n >= u.div {
			return strconv.FormatFloat(math.Round(n/u.div*10)/10, 'f', -1, 64) + u.name
		}
	}
	return strconv.FormatFloat(n, 'f', -1, 64) + "B"
}
