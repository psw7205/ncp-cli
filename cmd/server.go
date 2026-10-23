package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newServer(app *App) *cobra.Command {
	vs := func() *api.VServer { return api.NewVServer(app.client, app.region) }

	return service("server", "서버(VPC) · NIC 조회 — NKS 워커 노드도 서버로 보인다",
		leaf(spec{line: "server list", describe: "서버 목록 — 상태·스펙·IP·반납 보호", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				servers, err := vs().Servers(c.Context())
				if err != nil {
					return err
				}
				return app.emit(c, servers, func(w io.Writer) { renderServerList(w, servers, app.region) })
			}),

		leaf(spec{line: "server nics [serverInstanceNo|name]", describe: "NIC 목록 — IP·subnet·ACG·인스턴스 (서버가 아닌 인스턴스 포함)", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				instanceNo := ""
				if ref := arg(args, 0); ref != "" {
					no, err := vs().ResolveServerNo(c.Context(), ref)
					if err != nil {
						return err
					}
					instanceNo = no
				}
				nics, err := vs().NICs(c.Context(), instanceNo)
				if err != nil {
					return err
				}
				return app.emit(c, nics, func(w io.Writer) { renderNICs(w, nics) })
			}),
	)
}

func renderServerList(w io.Writer, servers []map[string]any, region string) {
	if len(servers) == 0 {
		fmt.Fprintf(w, "(region %s 에 서버 없음)\n", region)
		return
	}
	for _, s := range servers {
		// 베어메탈은 serverSpecCode 가 없어(문서 응답 예시) 상품 코드로 대신한다.
		spec := api.Str(s, "serverSpecCode")
		if spec == "" {
			spec = api.Str(s, "serverProductCode")
		}
		var ips []string
		for _, n := range api.Objs(s, "networkInterfaceList") {
			ips = append(ips, api.Str(n, "ip"))
		}
		fmt.Fprintf(w, "%s [%s] no=%s %s %s ip=%s pub=%s vpcNo=%s subnetNo=%s protect=%s\n",
			api.Str(s, "serverName"), api.Str(s, "serverInstanceStatus", "code"), api.Str(s, "serverInstanceNo"),
			api.Str(s, "zoneCode"), spec, orDash(strings.Join(ips, ",")), orDash(api.Str(s, "publicIp")),
			api.Str(s, "vpcNo"), api.Str(s, "subnetNo"), yn(api.Bool(s, "isProtectServerTermination")))
	}
}

func renderNICs(w io.Writer, nics []map[string]any) {
	if len(nics) == 0 {
		fmt.Fprintln(w, "(NIC 없음)")
		return
	}
	for _, n := range nics {
		fmt.Fprintf(w, "%s no=%s %s %s [%s] subnetNo=%s acg=%s instanceNo=%s\n",
			api.Str(n, "networkInterfaceName"), api.Str(n, "networkInterfaceNo"), orDash(api.Str(n, "deviceName")), api.Str(n, "ip"),
			api.Str(n, "networkInterfaceStatus", "code"), api.Str(n, "subnetNo"),
			orDash(strings.Join(api.StrList(n, "accessControlGroupNoList"), ",")), orDash(api.Str(n, "instanceNo")))
	}
}
