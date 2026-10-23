package cmd

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newVPC(app *App) *cobra.Command {
	vpc := func() *api.VPC { return api.NewVPC(app.client) }

	// vpcNo 를 받는 커맨드는 리전을 NCP_REGION 으로 고정하고, vpcNo 가 없으면 리전 전체를 본다.
	scope := func(vpcNo string) string {
		if vpcNo == "" {
			return "region " + app.region
		}
		return "region " + app.region + " vpcNo=" + vpcNo
	}

	return service("vpc", "VPC · Subnet · 라우트 테이블 · NACL · NAT Gateway · Peering 조회",
		leaf(spec{
			line:     "vpc list [regionCode]",
			describe: "VPC 목록과 각 VPC 의 subnet 을 함께 출력 (자격증명·서명·도달성 확인용)",
			min:      0, max: 1,
		}, func(c *cobra.Command, args []string) error {
			region := app.region
			if r := arg(args, 0); r != "" {
				region = r
			}
			vpcs, err := vpc().ListWithSubnets(c.Context(), region)
			if err != nil {
				return err
			}
			return app.emit(c, vpcs, func(w io.Writer) { renderVPCList(w, vpcs, region) })
		}),

		leaf(spec{line: "vpc routes [vpcNo]", describe: "라우트 테이블별 연관 subnet 과 라우트", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				tables, err := vpc().RouteTables(c.Context(), app.region, arg(args, 0))
				if err != nil {
					return err
				}
				return app.emit(c, tables, func(w io.Writer) { renderRouteTables(w, tables, scope(arg(args, 0))) })
			}),

		leaf(spec{line: "vpc nacl [vpcNo]", describe: "Network ACL 별 적용 subnet 과 inbound/outbound 규칙", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				acls, err := vpc().NetworkACLs(c.Context(), app.region, arg(args, 0))
				if err != nil {
					return err
				}
				return app.emit(c, acls, func(w io.Writer) { renderNetworkACLs(w, acls, scope(arg(args, 0))) })
			}),

		leaf(spec{line: "vpc nat [vpcNo]", describe: "NAT Gateway 목록 — 유형·zone·subnet·IP·상태", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				gws, err := vpc().NatGateways(c.Context(), app.region, arg(args, 0))
				if err != nil {
					return err
				}
				return app.emit(c, gws, func(w io.Writer) { renderNatGateways(w, gws, scope(arg(args, 0))) })
			}),

		leaf(spec{line: "vpc peering", describe: "VPC Peering 목록 — 요청·수락 VPC, 역방향 여부", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				peers, err := vpc().Peerings(c.Context(), app.region)
				if err != nil {
					return err
				}
				return app.emit(c, peers, func(w io.Writer) { renderPeerings(w, peers, scope("")) })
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

func renderSubnetRefs(w io.Writer, subnets []map[string]any) {
	for _, s := range subnets {
		fmt.Fprintf(w, "  subnet subnetNo=%s %s %s zone=%s\n",
			api.Str(s, "subnetNo"), api.Str(s, "subnetName"), api.Str(s, "subnet"), api.Str(s, "zoneCode"))
	}
}

// nameNo 는 "name(no)" 이고 번호가 비면 이름만 낸다 — LOCAL 라우트는 targetNo 가 빈 문자열로 온다.
func nameNo(name, no string) string {
	if no == "" {
		return name
	}
	return name + "(" + no + ")"
}

func renderRouteTables(w io.Writer, tables []map[string]any, scope string) {
	if len(tables) == 0 {
		fmt.Fprintf(w, "(%s 에 라우트 테이블 없음)\n", scope)
		return
	}
	for _, t := range tables {
		fmt.Fprintf(w, "RouteTable routeTableNo=%s %s %s default=%s vpcNo=%s (%s)\n",
			api.Str(t, "routeTableNo"), api.Str(t, "routeTableName"), api.Str(t, "supportedSubnetType", "code"),
			yn(api.Bool(t, "isDefault")), api.Str(t, "vpcNo"), api.Str(t, "routeTableStatus", "code"))
		renderSubnetRefs(w, api.AsObjs(t["subnetList"]))
		for _, r := range api.AsObjs(t["routeList"]) {
			fmt.Fprintf(w, "  route %s -> %s %s\n", api.Str(r, "destinationCidrBlock"),
				api.Str(r, "targetType", "code"), nameNo(api.Str(r, "targetName"), api.Str(r, "targetNo")))
		}
	}
}

func renderNetworkACLs(w io.Writer, acls []map[string]any, scope string) {
	if len(acls) == 0 {
		fmt.Fprintf(w, "(%s 에 Network ACL 없음)\n", scope)
		return
	}
	for _, a := range acls {
		fmt.Fprintf(w, "NACL networkAclNo=%s %s default=%s vpcNo=%s (%s)\n",
			api.Str(a, "networkAclNo"), api.Str(a, "networkAclName"), yn(api.Bool(a, "isDefault")),
			api.Str(a, "vpcNo"), api.Str(a, "networkAclStatus", "code"))
		renderSubnetRefs(w, api.AsObjs(a["subnetList"]))
		rules := api.AsObjs(a["networkAclRuleList"])
		if len(rules) == 0 {
			fmt.Fprintln(w, "  (규칙 없음)")
		}
		for _, r := range rules {
			// 규칙 대상은 ipBlock 과 Deny-Allow Group 중 하나로 온다.
			target := "ip=" + api.Str(r, "ipBlock")
			if api.Str(r, "ipBlock") == "" {
				target = "group=" + api.Str(r, "denyAllowGroupNo")
			}
			fmt.Fprintf(w, "  %s priority=%s %s %s port=%s %s\n",
				api.Str(r, "networkAclRuleType", "code"), api.Str(r, "priority"), api.Str(r, "protocolType", "code"),
				target, orDash(api.Str(r, "portRange")), api.Str(r, "ruleAction", "code"))
		}
	}
}

func renderNatGateways(w io.Writer, gws []map[string]any, scope string) {
	if len(gws) == 0 {
		fmt.Fprintf(w, "(%s 에 NAT Gateway 없음)\n", scope)
		return
	}
	for _, g := range gws {
		fmt.Fprintf(w, "%s natGatewayInstanceNo=%s %s zone=%s subnet=%s private=%s public=%s vpc=%s (%s)\n",
			api.Str(g, "natGatewayName"), api.Str(g, "natGatewayInstanceNo"), api.Str(g, "natGatewayType", "code"),
			api.Str(g, "zoneCode"), nameNo(api.Str(g, "subnetName"), api.Str(g, "subnetNo")),
			orDash(api.Str(g, "privateIp")), orDash(api.Str(g, "publicIp")),
			nameNo(api.Str(g, "vpcName"), api.Str(g, "vpcNo")), api.Str(g, "natGatewayInstanceStatus", "code"))
	}
}

func renderPeerings(w io.Writer, peers []map[string]any, scope string) {
	if len(peers) == 0 {
		fmt.Fprintf(w, "(%s 에 VPC Peering 없음)\n", scope)
		return
	}
	for _, p := range peers {
		fmt.Fprintf(w, "%s vpcPeeringInstanceNo=%s %s %s -> %s %s reverse=%s crossAccount=%s (%s)\n",
			api.Str(p, "vpcPeeringName"), api.Str(p, "vpcPeeringInstanceNo"),
			nameNo(api.Str(p, "sourceVpcName"), api.Str(p, "sourceVpcNo")), api.Str(p, "sourceVpcIpv4CidrBlock"),
			nameNo(api.Str(p, "targetVpcName"), api.Str(p, "targetVpcNo")), api.Str(p, "targetVpcIpv4CidrBlock"),
			yn(api.Bool(p, "hasReverseVpcPeering")), yn(api.Bool(p, "isBetweenAccounts")),
			api.Str(p, "vpcPeeringInstanceStatus", "code"))
	}
}
