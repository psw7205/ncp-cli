// Cloud DB for PostgreSQL (VPC) — NCP 공통 API(`ncloud.apigw.ntruss.com`)에 속한다.
// 성공 봉투는 VPC 와 같은 `{action}Response` 래퍼지만, 실패(없는 인스턴스 번호 등)는 Billing 처럼
// HTTP 400 + `{ responseError: { returnCode, returnMessage } }` 로 온다.
// 공식 스펙: https://api.ncloud-docs.com/docs/database-vpostgresql

package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const pgHost = "https://ncloud.apigw.ntruss.com"

type PG struct {
	c      *Client
	host   string
	region string
}

func NewPG(c *Client, region string) *PG { return &PG{c: c, host: pgHost, region: region} }

// call 은 `{action}Response` 를 벗겨 준다. extra 는 `&k=v` 꼴로 이어 붙일 쿼리다.
func (s *PG) call(ctx context.Context, action, extra string) (map[string]any, error) {
	// responseFormatType=json 은 실질 필수다 — 빠지면 XML 이 와서 파싱이 실패한다.
	q := "?regionCode=" + encodeURIComponent(s.region) + "&responseFormatType=json" + extra
	m, err := commonGet(ctx, s.c, s.host, "/vpostgresql/v2/"+action+q)
	if err != nil {
		return nil, err
	}
	return Obj(m, action+"Response"), nil
}

func (s *PG) list(ctx context.Context, action, extra, key string) ([]map[string]any, error) {
	d, err := s.call(ctx, action, extra)
	if err != nil {
		return nil, err
	}
	return Objs(d, key), nil
}

func instanceNoQuery(no string) string { return "&cloudPostgresqlInstanceNo=" + encodeURIComponent(no) }

func (s *PG) Instances(ctx context.Context) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlInstanceList", "", "cloudPostgresqlInstanceList")
}

// Instance 의 응답도 목록 래퍼다(CloudPostgresqlInstanceList) — 원소 하나를 꺼낸다.
func (s *PG) Instance(ctx context.Context, no string) (map[string]any, error) {
	items, err := s.list(ctx, "getCloudPostgresqlInstanceDetail", instanceNoQuery(no), "cloudPostgresqlInstanceList")
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("instance '%s' 없음 — 'ncp pg list' 로 확인", no)
	}
	return items[0], nil
}

// ResolveInstance 는 이름으로 찾아도 상세 조회 결과를 돌려준다. 목록 API 원소는 엔진 버전·도메인·
// 스토리지 사용량·백업 설정·ACG 가 빠진 요약이라, 그대로 쓰면 이름과 번호의 결과가 달라진다.
func (s *PG) ResolveInstance(ctx context.Context, ref string) (map[string]any, error) {
	if ref == "" {
		return nil, errors.New("instance name 또는 instanceNo 가 필요하다")
	}
	if digitsPattern.MatchString(ref) {
		return s.Instance(ctx, ref)
	}
	items, err := s.Instances(ctx)
	if err != nil {
		return nil, err
	}
	m, err := PickOne(ref, items, RefSpec{
		Kind: "instance", Hint: "'ncp pg list' 로 확인",
		NameKey: "cloudPostgresqlServiceName", IDKey: "cloudPostgresqlInstanceNo", IDLabel: "instanceNo",
		Detail: func(m map[string]any) string { return "(" + Str(m, "cloudPostgresqlInstanceStatusName") + ")" },
	})
	if err != nil {
		return nil, err
	}
	return s.Instance(ctx, Str(m, "cloudPostgresqlInstanceNo"))
}

// Backups 는 인스턴스별 백업 요약이다 — 이 API 는 인스턴스 번호를 받지 않는다.
func (s *PG) Backups(ctx context.Context) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlBackupList", "", "cloudPostgresqlBackupList")
}

func (s *PG) BackupFiles(ctx context.Context, no string) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlBackupDetailList", instanceNoQuery(no), "cloudPostgresqlBackupDetailList")
}

func (s *PG) Databases(ctx context.Context, no string) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlDatabaseList", instanceNoQuery(no), "cloudPostgresqlDatabaseList")
}

func (s *PG) Users(ctx context.Context, no string) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlUserList", instanceNoQuery(no), "cloudPostgresqlUserList")
}

func (s *PG) ImageProducts(ctx context.Context) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlImageProductList", "", "productList")
}

func (s *PG) Products(ctx context.Context, imageProductCode string) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlProductList",
		"&cloudPostgresqlImageProductCode="+encodeURIComponent(imageProductCode), "productList")
}

// Delete 는 반납 보호가 켜진 인스턴스를 API 가 거부한다. 보호 해제 API 는 없다(콘솔 전용).
func (s *PG) Delete(ctx context.Context, no string) error {
	_, err := s.call(ctx, "deleteCloudPostgresqlInstance", instanceNoQuery(no))
	return err
}

// PickServer 는 인스턴스(상세 또는 목록 원소)의 서버 하나를 고른다. ref 가 비면 서버가 하나뿐일
// 때는 그것, 여럿이면 Primary 다 — 서버 로그·재시작의 대상은 보통 Primary 이고, HA 의 Secondary 는
// 재시작 대상도 아니다.
func PickServer(inst map[string]any, ref string) (map[string]any, error) {
	servers := Objs(inst, "cloudPostgresqlServerInstanceList")
	spec := RefSpec{
		Kind: "server", Hint: "'ncp pg get " + Str(inst, "cloudPostgresqlServiceName") + "' 로 확인",
		NameKey: "cloudPostgresqlServerName", IDKey: "cloudPostgresqlServerInstanceNo", IDLabel: "serverInstanceNo",
		Detail: func(m map[string]any) string { return "(" + Str(m, "cloudPostgresqlServerRole", "codeName") + ")" },
	}
	if ref == "" {
		if len(servers) == 1 {
			return servers[0], nil
		}
		for _, sv := range servers {
			if Str(sv, "cloudPostgresqlServerRole", "code") == pgRolePrimary {
				return sv, nil
			}
		}
		return nil, fmt.Errorf("Primary 서버가 없다 — 서버 이름 또는 serverInstanceNo 를 지정할 것 (%s)", spec.Hint)
	}
	if digitsPattern.MatchString(ref) {
		spec.NameKey = "cloudPostgresqlServerInstanceNo"
	}
	return PickOne(ref, servers, spec)
}

const (
	pgRolePrimary   = "M"
	PGRoleSecondary = "H"
)

func serverNoQuery(no string) string {
	return "&cloudPostgresqlServerInstanceNo=" + encodeURIComponent(no)
}

// ServerLogs — pageNo 없이 부르면 전량이 온다(실측 27건 = totalRows). pageNo 를 주면 0-base 다.
func (s *PG) ServerLogs(ctx context.Context, serverNo string) ([]map[string]any, error) {
	return s.list(ctx, "getDbServerLogList", "&logType=POSTGRESQL_LOG"+serverNoQuery(serverNo), "cloudPostgresqlDbServerLogList")
}

func (s *PG) TargetVPCs(ctx context.Context) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlTargetVpcList", "", "targetVpcList")
}

// TargetSubnets — 없는 vpcNo 에도 에러 없이 빈 목록이 온다(실측). 호출 전에 vpcNo 를
// TargetVPCs 로 확인한다.
func (s *PG) TargetSubnets(ctx context.Context, vpcNo, imageProductCode string) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlTargetSubnetList",
		"&vpcNo="+encodeURIComponent(vpcNo)+"&cloudPostgresqlImageProductCode="+encodeURIComponent(imageProductCode),
		"targetSubnetList")
}

func (s *PG) ResolveTargetVPC(ctx context.Context, ref string) (map[string]any, error) {
	vpcs, err := s.TargetVPCs(ctx)
	if err != nil {
		return nil, err
	}
	spec := RefSpec{
		Kind: "vpc", Hint: "'ncp pg vpcs' 로 확인",
		NameKey: "vpcName", IDKey: "vpcNo", IDLabel: "vpcNo",
		Detail: func(m map[string]any) string { return Str(m, "ipv4Cidr") },
	}
	if digitsPattern.MatchString(ref) {
		spec.NameKey = "vpcNo"
	}
	return PickOne(ref, vpcs, spec)
}

// Buckets — 서버 번호(cloudPostgresqlServerInstanceNo)를 주면 그 서버가 접근할 수 있는 버킷으로
// 좁힌다고 문서에 있지만, 실측에서는 Primary·Secondary·생략이 모두 같은 목록이었다. 그래서 받지 않는다.
func (s *PG) Buckets(ctx context.Context) ([]map[string]any, error) {
	return s.list(ctx, "getCloudPostgresqlBucketList", "", "cloudPostgresqlBucketList")
}

func (s *PG) AddDatabases(ctx context.Context, instanceNo, owner string, names []string) error {
	q := instanceNoQuery(instanceNo)
	for i, n := range names {
		q += fmt.Sprintf("&cloudPostgresqlDatabaseList.%d.name=%s&cloudPostgresqlDatabaseList.%d.owner=%s",
			i+1, encodeURIComponent(n), i+1, encodeURIComponent(owner))
	}
	_, err := s.call(ctx, "addCloudPostgresqlDatabaseList", q)
	return err
}

func (s *PG) DeleteDatabases(ctx context.Context, instanceNo string, names []string) error {
	_, err := s.call(ctx, "deleteCloudPostgresqlDatabaseList", instanceNoQuery(instanceNo)+userOrDBNames("Database", names))
	return err
}

func (s *PG) DeleteUsers(ctx context.Context, instanceNo string, names []string) error {
	_, err := s.call(ctx, "deleteCloudPostgresqlUserList", instanceNoQuery(instanceNo)+userOrDBNames("User", names))
	return err
}

func userOrDBNames(kind string, names []string) string {
	q := ""
	for i, n := range names {
		q += fmt.Sprintf("&cloudPostgresql%sList.%d.name=%s", kind, i+1, encodeURIComponent(n))
	}
	return q
}

// PGUser 는 사용자 추가·변경 한 건이다. 변경에서는 빈 ClientCIDR·Password, nil Replication 을
// 보내지 않는다 — isReplicationRole=false 를 기본값으로 실으면 변경 요청이 권한을 조용히 회수한다.
type PGUser struct {
	Name        string
	ClientCIDR  string
	Password    string
	Replication *bool
}

func (u PGUser) query() string {
	q := "&cloudPostgresqlUserList.1.name=" + encodeURIComponent(u.Name)
	if u.ClientCIDR != "" {
		q += "&cloudPostgresqlUserList.1.clientCidr=" + encodeURIComponent(u.ClientCIDR)
	}
	if u.Password != "" {
		q += "&cloudPostgresqlUserList.1.password=" + encodeURIComponent(u.Password)
	}
	if u.Replication != nil {
		q += fmt.Sprintf("&cloudPostgresqlUserList.1.isReplicationRole=%t", *u.Replication)
	}
	return q
}

func (s *PG) AddUser(ctx context.Context, instanceNo string, u PGUser) error {
	return s.callWithPassword(ctx, "addCloudPostgresqlUserList", instanceNo, u)
}

func (s *PG) ChangeUser(ctx context.Context, instanceNo string, u PGUser) error {
	return s.callWithPassword(ctx, "changeCloudPostgresqlUserList", instanceNo, u)
}

// callWithPassword — 비밀번호가 쿼리스트링으로 간다(문서상 GET·POST 모두 쿼리 파라미터). 전송 실패의
// *url.Error 는 요청 URL 전체를 문장에 싣고, 응답 본문이 파라미터를 되울릴 수도 있으므로 에러에서
// 원문·인코딩 두 형태를 모두 지운다.
func (s *PG) callWithPassword(ctx context.Context, action, instanceNo string, u PGUser) error {
	_, err := s.call(ctx, action, instanceNoQuery(instanceNo)+u.query())
	if err == nil || u.Password == "" {
		return err
	}
	msg := err.Error()
	redacted := strings.NewReplacer(encodeURIComponent(u.Password), "****", u.Password, "****").Replace(msg)
	if redacted == msg {
		return err
	}
	return errors.New(redacted)
}

// Reboot 은 Standalone·Primary·Read Replica 서버만 받는다(문서). 응답은 인스턴스 목록이다.
func (s *PG) Reboot(ctx context.Context, serverNo string) error {
	_, err := s.call(ctx, "rebootCloudPostgresqlServerInstance", serverNoQuery(serverNo))
	return err
}
