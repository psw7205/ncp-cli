package cmd

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newVPC(app *App) *cobra.Command {
	return service("vpc", "VPC · Subnet 조회",
		leaf(spec{
			line:     "vpc list [regionCode]",
			describe: "VPC 목록과 각 VPC 의 subnet 을 함께 출력 (자격증명·서명·도달성 확인용)",
			min:      0, max: 1,
		}, func(c *cobra.Command, args []string) error {
			region := app.region
			if r := arg(args, 0); r != "" {
				region = r
			}
			vpcs, err := api.NewVPC(app.client).ListWithSubnets(c.Context(), region)
			if err != nil {
				return err
			}
			return app.emit(c, vpcs, func(w io.Writer) { renderVPCList(w, vpcs, region) })
		}),
	)
}

func renderVPCList(w io.Writer, vpcs []map[string]any, region string) {
	if len(vpcs) == 0 {
		fmt.Fprintf(w, "(region %s 에 VPC 없음)\n", region)
		return
	}
	for _, v := range vpcs {
		// 코드성 필드는 {code, codeName} 중첩이다 — vpcStatus.code 로 꺼내야 한다.
		fmt.Fprintf(w, "VPC vpcNo=%s %s %s (%s)\n",
			api.Str(v, "vpcNo"), api.Str(v, "vpcName"), api.Str(v, "ipv4CidrBlock"), api.Str(v, "vpcStatus", "code"))
		for _, s := range api.AsObjs(v["subnetList"]) {
			fmt.Fprintf(w, "  subnetNo=%s %s zone=%s %s %s/%s\n",
				api.Str(s, "subnetNo"), api.Str(s, "subnetName"), api.Str(s, "zoneCode"),
				api.Str(s, "subnet"), api.Str(s, "subnetType", "code"), api.Str(s, "usageType", "code"))
		}
	}
}
