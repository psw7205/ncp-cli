// NCP API 공통 클라이언트. 서비스 모듈은 host 와 path 만 다르게 준다 — 이 파일은 서비스가
// 늘어도 늘지 않는다.

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

const DefaultTimeout = 30 * time.Second

type Client struct {
	accessKey string
	secretKey string
	site      *siteProfile
	http      *http.Client
}

// NewClient 는 키와 그 키가 속한 사이트를 한 계정으로 받는다. 서비스 생성자는 host 와 리전 표를
// 이 사이트에서 고른다.
func NewClient(site Site, accessKey, secretKey string) (*Client, error) {
	if site.p == nil {
		return nil, errors.New("api.NewClient: site required")
	}
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("api.NewClient: accessKey / secretKey required")
	}
	return &Client{accessKey: accessKey, secretKey: secretKey, site: site.p, http: &http.Client{Timeout: DefaultTimeout}}, nil
}

type Response struct {
	Status int
	OK     bool
	Text   string
	// JSON 은 본문이 JSON 이 아니면 nil 이다. 숫자는 json.Number 로 들어온다.
	JSON any
}

// Request 는 host 와 pathWithQuery 를 분리해 받는다. 서명 입력과 요청 URL 이 같은 문자열
// 하나에서 나오므로 "URL 은 이렇게, 서명은 저렇게" 류의 불일치 사고가 구조적으로 불가능하다.
//
// HTTP 상태를 판정하지 않는다 — 응답 봉투가 서비스 계열마다 달라 성공 판정은 서비스의 몫이다.
func (c *Client) Request(ctx context.Context, host, method, pathWithQuery string, body any) (*Response, error) {
	var payload io.Reader
	if body != nil {
		buf := &bytes.Buffer{}
		enc := json.NewEncoder(buf)
		// HTML escape 를 켜 두면 '&' 를 담은 시크릿 값이 유니코드 이스케이프로 저장되어 쓰는
		// 쪽에서만 드러난다.
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return nil, err
		}
		payload = bytes.NewReader(bytes.TrimRight(buf.Bytes(), "\n"))
	}

	req, err := http.NewRequestWithContext(ctx, method, host+pathWithQuery, payload)
	if err != nil {
		return nil, err
	}

	// apigw 는 타임스탬프를 초가 아니라 **밀리초**로 받는다. 초를 넣으면 5분 skew 검사에 걸린다.
	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// Header.Set 은 이름을 canonical form 으로 바꾼다. 맵에 직접 넣어 문서의 소문자 헤더 이름을
	// 그대로 보낸다 — 게이트웨이의 대소문자 처리를 추측하지 않는다.
	req.Header["Content-type"] = []string{"application/json"}
	req.Header["x-ncp-apigw-timestamp"] = []string{timestamp}
	req.Header["x-ncp-iam-access-key"] = []string{c.accessKey}
	req.Header["x-ncp-apigw-signature-v2"] = []string{
		Sign(method, pathWithQuery, timestamp, c.accessKey, c.secretKey),
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	r := &Response{
		Status: res.StatusCode,
		OK:     res.StatusCode >= 200 && res.StatusCode < 300,
		Text:   string(raw),
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	// 기본 디코딩은 숫자를 float64 로 만든다. registerDate(1753065580243) 같은 ms 타임스탬프가
	// --json 재직렬화에서 1.753065580243e+12 가 되어 값이 달라진다.
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err == nil {
		r.JSON = v
	}
	return r, nil
}
