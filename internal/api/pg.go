// Cloud DB for PostgreSQL (VPC) — NCP 공통 API(`ncloud.apigw.ntruss.com`)에 속한다.
// 성공 봉투는 VPC 와 같은 `{action}Response` 래퍼지만, 실패(없는 인스턴스 번호 등)는 Billing 처럼
// HTTP 400 + `{ responseError: { returnCode, returnMessage } }` 로 온다.
// 공식 스펙: https://api.ncloud-docs.com/docs/database-vpostgresql

package api

import (
	"context"
	"errors"
	"fmt"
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
