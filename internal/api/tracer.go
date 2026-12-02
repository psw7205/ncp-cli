// Cloud Activity Tracer — signature v2 계열이고 host 에 path prefix 가 없어 서명은 공통 클라이언트 그대로다.
// API 는 작업 내역 조회 하나뿐이다. 응답은 래퍼 없이 `{ page, size, itemCount, hasMore, items }` 에
// 문서에 없는 `totalElements`·`totalPages` 가 붙어 온다(실호출 확인). 항목은 최신순이다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/management-cloudactivitytracer

package api

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	tracerHost    = "https://cloudactivitytracer.apigw.ntruss.com"
	tracerTimeout = 20 * time.Second

	// TracerPageSize 는 문서의 size 상한이다.
	TracerPageSize = 100
	// TracerRetention — 작업 내역은 90일 보관 후 삭제된다(guide cat-activities).
	TracerRetention = 90 * Day
)

type Tracer struct {
	c    *Client
	host string
}

func NewTracer(c *Client) *Tracer { return &Tracer{c: c, host: tracerHost} }

// TracerQuery 는 요청 바디다. 시각은 ms 다.
type TracerQuery struct {
	FromEventTime int64  `json:"fromEventTime"`
	ToEventTime   int64  `json:"toEventTime"`
	NRN           string `json:"nrn,omitempty"`
	Page          int    `json:"page"`
	Size          int    `json:"size"`
}

// NewTracerQuery — 구간 전체가 보관 기간 밖이면 API 는 에러 없이 빈 목록을 준다(실호출 확인).
// "작업 없음" 으로 읽히지 않게 왕복 전에 거부한다.
func NewTracerQuery(from, to time.Time, nrn string, page int, now time.Time) (TracerQuery, error) {
	if oldest := now.Add(-TracerRetention); !to.After(oldest) {
		return TracerQuery{}, fmt.Errorf("작업 내역은 90일만 보관된다 — 끝 시각 %s 이 보관 시작 %s 보다 이르면 빈 결과만 온다",
			ISOSeconds(to), ISOSeconds(oldest))
	}
	return TracerQuery{
		FromEventTime: from.UnixMilli(), ToEventTime: to.UnixMilli(),
		NRN: nrn, Page: page, Size: TracerPageSize,
	}, nil
}

func (s *Tracer) Activities(ctx context.Context, q TracerQuery) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, tracerTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, "POST", "/api/v1/activities", q)
	if err != nil {
		return nil, err
	}
	if err := checkEnvelope(r); err != nil {
		// 다른 계정·잘못된 형식의 NRN 은 권한 오류처럼 403 `Unauthorized {0}.` 로 온다(실호출 확인).
		// 이 계정에 없는 리소스의 NRN 은 에러 없이 빈 목록이다.
		var apiErr *APIError
		if q.NRN != "" && errors.As(err, &apiErr) && apiErr.Code == "403" {
			return nil, fmt.Errorf("%w — nrn 이 이 계정 리소스의 것인지 확인할 것 (형식 nrn:PUB:<상품>:<리전>:<회원번호>:<유형>/<id>, 'ncp tracer list' 출력의 nrn 을 쓴다)", err)
		}
		return nil, err
	}
	m, isObj := r.JSON.(map[string]any)
	if !isObj {
		return nil, &HTTPError{Status: r.Status, Text: r.Text}
	}
	return m, nil
}
