// 에러 타입과 apigw 공통 봉투 검사.
//
// 봉투 언랩은 서비스마다 다르지만 apigw 공통 `error` 봉투와 HTTP 실패 문장은 공통이라
// 한 곳에 둔다.

package api

import (
	"encoding/json"
	"fmt"
	"strings"
)

type APIError struct {
	Code    string
	Message string
	Details string
	// Raw 는 위 세 필드가 모두 비었을 때만 쓰인다 — 형태가 다른 error 봉투를 삼키지 않는다.
	Raw string
}

func (e *APIError) Error() string {
	parts := make([]string, 0, 3)
	for _, p := range []string{e.Code, e.Message, e.Details} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return "API error — " + e.Raw
	}
	return "API error — " + strings.Join(parts, " / ")
}

type HTTPError struct {
	Status int
	Text   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d — %s", e.Status, truncate(e.Text, 500))
}

// checkEnvelope 는 apigw 공통 실패만 판정한다. 서비스별 봉투(edge 의 code, subaccount 의
// success)는 각 서비스가 이어서 본다.
//
// 검사 순서가 계약이다. NCP 는 200 본문에도 error 를 실어 보내고 4xx 일 때도 본문 error 가
// 원문 text 보다 구체적이다 — 뒤집으면 4xx + error 케이스가 'HTTP 401 — <원문>' 으로 뭉개진다.
func checkEnvelope(r *Response) error {
	if err := gatewayError(r); err != nil {
		return err
	}
	return httpFailure(r)
}

// gatewayError 와 httpFailure 는 checkEnvelope 의 두 단계다. 실패를 4xx + 서비스 고유 본문으로
// 보내는 서비스(billing 의 responseError, insight 의 msg, logs 의 code)는 그 검사를 둘 사이에
// 끼워야 한다 — checkEnvelope 를 먼저 부르면 그 본문이 'HTTP 400 — <원문>' 으로 뭉개진다.
func gatewayError(r *Response) error {
	m, ok := r.JSON.(map[string]any)
	if !ok {
		return nil
	}
	e := Obj(m, "error")
	if e == nil {
		return nil
	}
	return &APIError{
		Code:    Str(e, "errorCode"),
		Message: Str(e, "message"),
		Details: Str(e, "details"),
		Raw:     compact(e),
	}
}

func httpFailure(r *Response) error {
	if !r.OK || r.JSON == nil {
		return &HTTPError{Status: r.Status, Text: r.Text}
	}
	return nil
}

func compact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// 바이트로 자르면 한글 에러 본문에서 잘린 rune 이 남으므로 rune 단위로 자른다.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
