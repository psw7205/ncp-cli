package cmd

import (
	"fmt"
	"io"
	"regexp"

	"github.com/spf13/cobra"

	"ncp-cli/internal/api"
)

func newNKS(app *App) *cobra.Command {
	nks := func() *api.NKS { return api.NewNKS(app.client, app.region) }

	// ref 를 받는 커맨드는 min 0 이다. 인자가 없을 때의 메시지("cluster name 또는 uuid 가 필요하다")는
	// ResolveCluster 가 낸다.
	resolved := func(c *cobra.Command, args []string) (map[string]any, error) {
		return nks().ResolveCluster(c.Context(), arg(args, 0))
	}

	return service("nks", "Kubernetes Service — 클러스터·노드풀·노드·kubeconfig 조회",
		leaf(spec{line: "nks list", describe: "클러스터 목록", min: 0, max: 0},
			func(c *cobra.Command, _ []string) error {
				clusters, err := nks().Clusters(c.Context())
				if err != nil {
					return err
				}
				return app.emit(c, clusters, func(w io.Writer) { renderNKSList(w, clusters, app.region) })
			}),

		leaf(spec{line: "nks get <name|uuid>", describe: "클러스터 상세 — 네트워크·인증·노드풀 요약 포함", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				cluster, err := resolved(c, args)
				if err != nil {
					return err
				}
				return app.emit(c, cluster, func(w io.Writer) { renderNKSCluster(w, cluster) })
			}),

		leaf(spec{line: "nks nodepools <name|uuid>", describe: "노드풀 목록 — 스펙·오토스케일·label·taint", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				cluster, err := resolved(c, args)
				if err != nil {
					return err
				}
				pools, err := nks().NodePools(c.Context(), cluster)
				if err != nil {
					return err
				}
				return app.emit(c, pools, func(w io.Writer) { renderNKSNodePools(w, pools) })
			}),

		leaf(spec{line: "nks nodes <name|uuid>", describe: "워커 노드 목록 — 상태·IP·스펙", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				cluster, err := resolved(c, args)
				if err != nil {
					return err
				}
				nodes, err := nks().Nodes(c.Context(), api.Str(cluster, "uuid"))
				if err != nil {
					return err
				}
				return app.emit(c, nodes, func(w io.Writer) { renderNKSNodes(w, nodes) })
			}),

		// 문서는 IAM 인증(2022-02-13 이후 생성) 클러스터에서 "조회할 수 없다"고 하지만, 실측으로는
		// 200 과 함께 users 섹션이 빠진 뼈대(CA·서버 주소·컨텍스트)가 온다. kubectl 인증까지
		// 하려면 ncp-iam-authenticator 로 user 를 채워야 한다.
		leaf(spec{line: "nks kubeconfig <name|uuid>", describe: "kubeconfig 원문 출력 — IAM 인증 클러스터는 users 없는 뼈대만 온다", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				cluster, err := resolved(c, args)
				if err != nil {
					return err
				}
				kc, err := nks().Kubeconfig(c.Context(), api.Str(cluster, "uuid"))
				if err != nil {
					return err
				}
				// stdout 은 `> kubeconfig.yaml` 리다이렉트용으로 원문만 내보내고, 안내는 stderr 로 분리한다.
				if err := app.emit(c, kc, func(w io.Writer) { fmt.Fprintln(w, kc) }); err != nil {
					return err
				}
				if warning := kubeconfigWarning(kc); warning != "" {
					fmt.Fprintln(c.ErrOrStderr(), warning)
				}
				return nil
			}),

		leaf(spec{line: "nks versions [XEN|KVM]", describe: "클러스터를 생성할 수 있는 k8s 버전 목록", min: 0, max: 1},
			func(c *cobra.Command, args []string) error {
				versions, err := nks().Versions(c.Context(), arg(args, 0))
				if err != nil {
					return err
				}
				return app.emit(c, versions, func(w io.Writer) { renderNKSVersions(w, versions) })
			}),
	)
}

var usersSection = regexp.MustCompile(`(?m)^users:`)

// kubeconfigWarning 은 users 섹션이 없을 때만 문장을 준다. stdout 은 원문 전용이라 이 안내는
// stderr 로 나가야 하고, 조건은 최상위 `users:` 섹션의 유무다.
func kubeconfigWarning(kubeconfig string) string {
	if usersSection.MatchString(kubeconfig) {
		return ""
	}
	return "주의: users 섹션 없음 — IAM 인증 클러스터는 ncp-iam-authenticator 로 user 를 구성한다" +
		" (https://guide.ncloud-docs.com/docs/k8s-iam-auth-kubeconfig)"
}

func renderNKSList(w io.Writer, clusters []map[string]any, region string) {
	if len(clusters) == 0 {
		fmt.Fprintf(w, "(region %s 에 클러스터 없음)\n", region)
		return
	}
	for _, c := range clusters {
		fmt.Fprintf(w, "%s [%s] k8s=%s nodes=%s %s %s uuid=%s\n",
			api.Str(c, "name"), api.Str(c, "status"), api.Str(c, "k8sVersion"), api.Str(c, "nodeCount"),
			api.Str(c, "hypervisorCode"), api.Str(c, "zoneCode"), api.Str(c, "uuid"))
	}
}

func renderNKSCluster(w io.Writer, c map[string]any) {
	r := rows{w: w, width: 16}
	regional := ""
	if api.Bool(c, "isRegional") {
		regional = " (regional)"
	}

	r.put("name", api.Str(c, "name"))
	r.put("uuid", api.Str(c, "uuid"))
	r.put("status", api.Str(c, "status"))
	r.put("k8sVersion", api.Str(c, "k8sVersion"))
	r.put("hypervisor", api.Str(c, "hypervisorCode"))
	r.putf("capacity", "%s (nodes %s/%s)", api.Str(c, "capacity"), api.Str(c, "nodeCount"), api.Str(c, "nodeMaxCount"))
	r.put("endpoint", api.Str(c, "endpoint"))
	r.putf("region/zone", "%s %s%s", api.Str(c, "regionCode"), api.Str(c, "zoneCode"), regional)
	r.putf("vpc", "%s vpcNo=%s", api.Str(c, "vpcName"), api.Str(c, "vpcNo"))
	r.put("subnets", joinOrDash(api.StrList(c, "subnetNoList")))
	r.put("lb private", joinOrDash(api.StrList(c, "lbPrivateSubnetNoList")))
	r.put("lb public", joinOrDash(api.StrList(c, "lbPublicSubnetNoList")))
	r.put("cni", dash(c, "kubeNetworkPlugin"))
	r.put("publicNetwork", yn(api.Bool(c, "publicNetwork")))
	r.putf("auth", "%s iamAuth=%s", dash(c, "authType"), yn(api.Bool(c, "iamAuth")))
	r.put("returnProtect", yn(api.Bool(c, "returnProtection")))
	r.put("auditLog", yn(api.Bool(c, "log", "audit")))
	r.put("loginKey", dash(c, "loginKeyName"))
	r.put("created", api.Str(c, "createdAt"))
	r.put("updated", api.Str(c, "updatedAt"))
	for _, p := range api.Objs(c, "nodePool") {
		r.putf("nodePool", "%s [%s] nodes=%s autoscale=%s",
			api.Str(p, "name"), api.Str(p, "status"), api.Str(p, "nodeCount"), autoscaleSummary(p))
	}
}

func renderNKSNodePools(w io.Writer, pools []map[string]any) {
	if len(pools) == 0 {
		fmt.Fprintln(w, "(노드풀 없음)")
		return
	}
	for _, p := range pools {
		// 스펙 코드는 하이퍼바이저에 따라 다른 필드로 온다 — KVM 은 serverSpecCode, XEN 은 productCode.
		spec := api.Str(p, "serverSpecCode")
		if api.At(p, "serverSpecCode") == nil {
			spec = api.Str(p, "productCode")
		}
		fmt.Fprintf(w, "%s [%s] k8s=%s nodes=%s spec=%s storage=%sGB zone=%s autoscale=%s instanceNo=%s\n",
			api.Str(p, "name"), api.Str(p, "status"), api.Str(p, "k8sVersion"), dash(p, "nodeCount"),
			spec, api.Str(p, "storageSize"), dash(p, "zoneCode"), autoscaleSummary(p), api.Str(p, "instanceNo"))
		for _, l := range api.Objs(p, "labels") {
			fmt.Fprintf(w, "  label %s=%s\n", api.Str(l, "key"), api.Str(l, "value"))
		}
		for _, t := range api.Objs(p, "taints") {
			fmt.Fprintf(w, "  taint %s=%s:%s\n", api.Str(t, "key"), api.Str(t, "value"), api.Str(t, "effect"))
		}
	}
}

func renderNKSNodes(w io.Writer, nodes []map[string]any) {
	if len(nodes) == 0 {
		fmt.Fprintln(w, "(워커 노드 없음)")
		return
	}
	for _, n := range nodes {
		pub := ""
		if p := api.Str(n, "publicIp"); p != "" {
			pub = " pub=" + p
		}
		fmt.Fprintf(w, "%s [%s/%s] %s%s pool=%s %s id=%s\n",
			api.Str(n, "name"), api.Str(n, "statusCode"), api.Str(n, "k8sStatus"),
			api.Str(n, "privateIp"), pub, api.Str(n, "nodePoolName"),
			api.Str(n, "serverSpec"), api.Str(n, "id"))
	}
}

func renderNKSVersions(w io.Writer, versions []map[string]any) {
	for _, v := range versions {
		fmt.Fprintf(w, "%-18s%s\n", api.Str(v, "value"), api.Str(v, "label"))
	}
}

func autoscaleSummary(p map[string]any) string {
	a := api.Obj(p, "autoscale")
	if a == nil || !api.Bool(a, "enabled") {
		return "off"
	}
	return api.Str(a, "min") + ".." + api.Str(a, "max")
}
