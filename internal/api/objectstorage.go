// Object Storage — S3 호환 API. apigw 계열이 아니라 서명이 SigV4(sigv4.go)이고 응답이 XML 이다.
// 그래서 Client.Request 를 거치지 않고 이 파일이 요청을 직접 만든다 — 자격증명만 Client 에서 빌린다.
//
// "S3 호환" 은 부분 호환이라 NCP 문서에 적힌 요청 형태만 쓴다.
//
//   - 문서에 있는 오퍼레이션만 부른다. 목록은 V1(marker) — 개요 문서는 V2 를 미지원으로 적었지만
//     KR 에서는 V2 도 200 이다(실측). 두 문서가 모두 적은 V1 을 쓴다
//   - path-style URL 만 쓴다 (`https://kr.object.ncloudstorage.com/{bucket}/{key}`)
//   - 체크섬 헤더(`x-amz-checksum-*`)와 aws-chunked 인코딩을 보내지 않는다. 본문은 UNSIGNED-PAYLOAD
//   - 응답 `Date` 로 시계 오차를 보정하지 않는다 — NCP 가 일부 응답에 1970년 Date 를 싣는다
//
// 공식 스펙: https://api.ncloud-docs.com/docs/storage-objectstorage

package api

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const objectStorageTimeout = 30 * time.Second

type objectStorageRegion struct{ name, endpoint string }

// 서명 scope 의 리전 이름은 NCP 가 검증하지 않는다고 문서에 적혀 있지만 도메인과 짝을 맞춰 둔다.
// 일본만 도메인이 ncpstorage.com 이다.
var objectStorageRegions = map[string]objectStorageRegion{
	"KR":   {"kr-standard", "https://kr.object.ncloudstorage.com"},
	"USWN": {"us-standard", "https://us.object.ncloudstorage.com"},
	"SGN":  {"sg-standard", "https://sg.object.ncloudstorage.com"},
	"JPN":  {"jp-standard", "https://jp.object.ncpstorage.com"},
	"DEN":  {"de-standard", "https://de.object.ncloudstorage.com"},
}

var objectStorageRegionCodes = []string{"KR", "USWN", "SGN", "JPN", "DEN"}

type ObjectStorage struct {
	accessKey, secretKey string
	endpoint             string
	region               string
	http                 *http.Client
	now                  func() time.Time
}

func NewObjectStorage(c *Client, region string) (*ObjectStorage, error) {
	r, ok := objectStorageRegions[region]
	if !ok {
		return nil, fmt.Errorf("Object Storage 미지원 리전 '%s' — 지원: %s", region, strings.Join(objectStorageRegionCodes, ", "))
	}
	return newObjectStorage(c, r.endpoint, r.name), nil
}

func newObjectStorage(c *Client, endpoint, region string) *ObjectStorage {
	// 다운로드·업로드는 크기에 비례해 걸리므로 Client 의 전체 30초 타임아웃을 쓸 수 없다.
	// 응답 헤더까지만 시간을 재고, 메타데이터 조회는 호출마다 context 로 끊는다.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = objectStorageTimeout
	// 기본 Transport 는 gzip 을 스스로 요청하고 풀어 준다. `Content-Encoding: gzip` 으로 저장된
	// 오브젝트가 다른 바이트로 받아지고 Content-Length 가 -1 이 되어 잘림 검사도 빠진다.
	tr.DisableCompression = true
	return &ObjectStorage{
		accessKey: c.accessKey, secretKey: c.secretKey,
		endpoint: endpoint, region: region,
		http: &http.Client{Transport: tr},
		now:  time.Now,
	}
}

type objectRequest struct {
	method      string
	bucket, key string
	query       [][2]string
	body        io.Reader
	size        int64
	contentType string
}

// do 는 서명한 요청을 보내고, 2xx 가 아니면 본문을 읽어 에러로 바꾼다. 성공 응답의 본문은
// 호출자가 닫는다.
func (s *ObjectStorage) do(ctx context.Context, o objectRequest) (*http.Response, error) {
	path := "/"
	if o.bucket != "" {
		path += uriEncode(o.bucket, true)
	}
	if o.key != "" {
		path += "/" + uriEncode(o.key, false)
	}
	query := canonicalQuery(o.query)
	target := s.endpoint + path
	if query != "" {
		target += "?" + query
	}

	req, err := http.NewRequestWithContext(ctx, o.method, target, o.body)
	if err != nil {
		return nil, err
	}
	payloadHash := emptyPayloadHash
	if o.body != nil {
		payloadHash = unsignedPayload
		req.ContentLength = o.size
		if o.size == 0 {
			// ContentLength 0 + 본문은 net/http 가 "길이 모름" 으로 보고 chunked 로 보낸다.
			req.Body = http.NoBody
		}
	}
	now := s.now()
	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           now.UTC().Format(amzDateLayout),
	}
	for name, v := range headers {
		if name != "host" {
			req.Header.Set(name, v)
		}
	}
	if o.contentType != "" {
		req.Header.Set("Content-Type", o.contentType)
	}
	req.Header.Set("Authorization", signV4(sigV4Request{
		Method: o.method, Path: path, Query: query, Headers: headers, PayloadHash: payloadHash,
	}, now, s.region, s.accessKey, s.secretKey))

	res, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return nil, objectStorageError(res.StatusCode, body)
}

// call 은 메타데이터 요청이다 — XML 본문을 다 읽어 객체로 바꾼다.
func (s *ObjectStorage) call(ctx context.Context, o objectRequest) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, objectStorageTimeout)
	defer cancel()
	res, err := s.do(ctx, o)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	m, err := decodeXML(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("XML 이 아닌 응답: %s", truncate(string(body), 200))
	}
	return m, nil
}

// objectStorageHints 는 S3 에러 코드에 이 CLI 맥락의 확인 지점을 덧붙인다. 범용 S3 도구의
// "Access Denied" 류 문장만으로는 키·권한·리전 중 어느 축이 틀렸는지 보이지 않는다.
var objectStorageHints = map[string]string{
	"SignatureDoesNotMatch": "서명 불일치 — NCLOUD_SECRET_KEY 가 NCLOUD_ACCESS_KEY 의 짝인지 확인",
	// KR 에서 맞는 키가 SGN·JPN 에서는 이 코드를 받았다(실측) — 키만 의심하면 헛돈다.
	"InvalidAccessKeyId":   "NCLOUD_ACCESS_KEY 오타이거나 NCP_REGION 이 다르다 — 한 리전에서 맞는 키도 다른 리전에서는 이 코드를 받는다",
	"AccessDenied":         "권한 없음 — 서브 계정의 Object Storage 정책과 버킷·오브젝트 ACL 확인",
	"RequestTimeTooSkewed": "로컬 시계가 서버와 어긋난다 — 시간 동기화 확인",
	"NoSuchBucket":         "없는 버킷 — 이름과 NCP_REGION 확인 ('ncp object buckets')",
	"NoSuchKey":            "없는 오브젝트 — 'ncp object ls' 로 키 확인",
	"NotImplemented":       "NCP Object Storage 가 지원하지 않는 기능",
	"MethodNotAllowed":     "NCP Object Storage 가 이 리소스에 허용하지 않는 메서드",
}

func objectStorageError(status int, body []byte) error {
	if m, err := decodeXML(bytes.NewReader(body)); err == nil && Str(m, "Code") != "" {
		code := Str(m, "Code")
		return &APIError{Code: code, Message: Str(m, "Message"), Details: objectStorageHints[code]}
	}
	// HEAD 는 본문이 없다. 상태 코드만으로 말할 수 있는 만큼만 말한다.
	switch status {
	case http.StatusNotFound:
		return &APIError{Code: "NotFound", Message: "버킷 또는 오브젝트가 없다"}
	case http.StatusForbidden:
		return &APIError{Code: "Forbidden", Message: "본문 없는 403 — 같은 버킷에 'ncp object ls <bucket>' 을 부르면 원인 코드가 온다"}
	}
	return &HTTPError{Status: status, Text: string(body)}
}

// decodeXML 은 S3 XML 응답을 map[string]any 로 바꾼다. 조회 응답을 구조체로 받지 않는 것과 같은
// 이유다 — 정의하지 않은 필드가 --json 에서 사라지면 안 된다.
//
// 규칙: 루트 원소는 벗긴다. 자식이 있는 원소는 객체, 없는 원소는 문자열이다(숫자도 문자열).
// 속성은 `@이름` 키다(ACL 의 Grantee `xsi:type`). xmlLists 의 원소는 하나뿐이어도 배열이다 —
// 그렇지 않으면 오브젝트가 하나인 목록과 여럿인 목록의 모양이 달라진다.
func decodeXML(r io.Reader) (map[string]any, error) {
	dec := xml.NewDecoder(r)
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if start, ok := tok.(xml.StartElement); ok {
			v, err := xmlElement(dec, start)
			if err != nil {
				return nil, err
			}
			if m, ok := v.(map[string]any); ok {
				return m, nil
			}
			return map[string]any{}, nil
		}
	}
}

var xmlLists = map[string]bool{
	"Bucket": true, "Contents": true, "CommonPrefixes": true, "Upload": true, "Part": true,
	"Grant": true, "CORSRule": true, "AllowedOrigin": true, "AllowedMethod": true,
	"AllowedHeader": true, "ExposeHeader": true,
}

func xmlElement(dec *xml.Decoder, start xml.StartElement) (any, error) {
	var obj map[string]any
	for _, a := range start.Attr {
		if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
			continue
		}
		if obj == nil {
			obj = map[string]any{}
		}
		obj["@"+a.Name.Local] = a.Value
	}
	var text strings.Builder
	hasChild := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			child, err := xmlElement(dec, t)
			if err != nil {
				return nil, err
			}
			if obj == nil {
				obj = map[string]any{}
			}
			hasChild = true
			name := t.Name.Local
			switch prev, seen := obj[name]; {
			case !seen && xmlLists[name]:
				obj[name] = []any{child}
			case !seen:
				obj[name] = child
			default:
				// 목록으로 알려지지 않은 원소가 반복되면 그때 배열로 바꾼다 — 값을 버리지 않는다.
				if list, ok := prev.([]any); ok {
					obj[name] = append(list, child)
				} else {
					obj[name] = []any{prev, child}
				}
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			switch {
			case obj == nil:
				// 키 이름의 앞뒤 공백도 키의 일부라 다듬지 않는다.
				return text.String(), nil
			case !hasChild && text.Len() > 0:
				obj["#text"] = text.String()
			}
			return obj, nil
		}
	}
}

// listOf 는 목록 원소 키를 항상 배열로 둔다. 빈 목록은 원소가 아예 없어 키가 빠진다 —
// --json 소비자가 키 유무로 분기하지 않게 한다.
func listOf(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if _, ok := m[k].([]any); !ok {
			m[k] = []any{}
		}
	}
	return m
}

// Buckets 는 계정의 버킷 목록이다. 응답은 리전 구분 없이 계정 전체를 준다.
func (s *ObjectStorage) Buckets(ctx context.Context) ([]map[string]any, error) {
	m, err := s.call(ctx, objectRequest{method: "GET"})
	if err != nil {
		return nil, err
	}
	return Objs(m, "Buckets", "Bucket"), nil
}

// ObjectListPage 는 한 번에 최대치다. 페이지를 자동으로 모으지 않는다 — 평평한 버킷은 키가
// 수백만 개라 한 커맨드가 끝나지 않는다. 다음 페이지는 NextMarker 로 이어 부른다.
const ObjectListPage = 1000

// List 는 prefix 아래 한 단계('/' 구분)의 오브젝트와 하위 prefix 다.
func (s *ObjectStorage) List(ctx context.Context, bucket, prefix, marker string) (map[string]any, error) {
	q := [][2]string{{"delimiter", "/"}, {"max-keys", fmt.Sprint(ObjectListPage)}}
	if prefix != "" {
		q = append(q, [2]string{"prefix", prefix})
	}
	if marker != "" {
		q = append(q, [2]string{"marker", marker})
	}
	m, err := s.call(ctx, objectRequest{method: "GET", bucket: bucket, query: q})
	if err != nil {
		return nil, err
	}
	m = listOf(m, "Contents", "CommonPrefixes")
	// V1 은 delimiter 가 있을 때만 NextMarker 를 준다고 규정하지만, 없으면 마지막 키가 다음 시작점이다.
	if Str(m, "IsTruncated") == "true" && Str(m, "NextMarker") == "" {
		var last string
		for _, c := range Objs(m, "Contents") {
			last = max(last, Str(c, "Key"))
		}
		for _, p := range Objs(m, "CommonPrefixes") {
			last = max(last, Str(p, "Prefix"))
		}
		m["NextMarker"] = last
	}
	return m, nil
}

// Head 는 오브젝트 메타데이터다. 응답 헤더 전부를 소문자 이름으로 준다 — x-amz-meta-* 가 그 안에 있다.
func (s *ObjectStorage) Head(ctx context.Context, bucket, key string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, objectStorageTimeout)
	defer cancel()
	res, err := s.do(ctx, objectRequest{method: "HEAD", bucket: bucket, key: key})
	if err != nil {
		return nil, err
	}
	res.Body.Close()
	return headerMap(res.Header), nil
}

func headerMap(h http.Header) map[string]any {
	out := make(map[string]any, len(h))
	for name, values := range h {
		out[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	return out
}

// Get 은 본문을 w 로 흘린다. 반환값은 응답 헤더와 쓴 바이트 수다.
func (s *ObjectStorage) Get(ctx context.Context, bucket, key string, w io.Writer) (map[string]any, int64, error) {
	res, err := s.do(ctx, objectRequest{method: "GET", bucket: bucket, key: key})
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	n, err := io.Copy(w, res.Body)
	if err != nil {
		return nil, n, err
	}
	// 연결이 끊겨도 io.Copy 는 EOF 로 끝날 수 있다. 길이가 다르면 잘린 파일이다.
	if res.ContentLength >= 0 && n != res.ContentLength {
		return nil, n, fmt.Errorf("다운로드가 %d / %d 바이트에서 끊겼다", n, res.ContentLength)
	}
	return headerMap(res.Header), n, nil
}

// Put 은 단일 요청 업로드다. 같은 키가 있으면 덮어쓴다(S3 규약). 반환값은 ETag 다.
func (s *ObjectStorage) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) (string, error) {
	if body == nil {
		body = http.NoBody
	}
	res, err := s.do(ctx, objectRequest{method: "PUT", bucket: bucket, key: key, body: body, size: size, contentType: contentType})
	if err != nil {
		return "", err
	}
	res.Body.Close()
	return strings.Trim(res.Header.Get("ETag"), `"`), nil
}

// Delete 는 S3 규약상 없는 키에도 204 를 준다. 오타를 성공으로 보고하지 않으려고 먼저 HEAD 한다.
func (s *ObjectStorage) Delete(ctx context.Context, bucket, key string) error {
	if _, err := s.Head(ctx, bucket, key); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, objectStorageTimeout)
	defer cancel()
	res, err := s.do(ctx, objectRequest{method: "DELETE", bucket: bucket, key: key})
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

// ACL 은 key 가 비면 버킷의 ACL 이다.
func (s *ObjectStorage) ACL(ctx context.Context, bucket, key string) (map[string]any, error) {
	m, err := s.call(ctx, objectRequest{method: "GET", bucket: bucket, key: key, query: [][2]string{{"acl", ""}}})
	if err != nil {
		return nil, err
	}
	if list := Obj(m, "AccessControlList"); list != nil {
		listOf(list, "Grant")
	}
	return m, nil
}

// CORS 는 규칙 목록이다. 설정이 없으면 404 NoSuchCORSConfiguration 이 오는데, 없는 것은 에러가 아니다.
func (s *ObjectStorage) CORS(ctx context.Context, bucket string) ([]map[string]any, error) {
	m, err := s.call(ctx, objectRequest{method: "GET", bucket: bucket, query: [][2]string{{"cors", ""}}})
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == "NoSuchCORSConfiguration" {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return Objs(m, "CORSRule"), nil
}

// Uploads 는 완료·중단되지 않은 멀티파트 업로드 첫 페이지(최대 1000건)다.
func (s *ObjectStorage) Uploads(ctx context.Context, bucket string) (map[string]any, error) {
	m, err := s.call(ctx, objectRequest{method: "GET", bucket: bucket, query: [][2]string{{"uploads", ""}}})
	if err != nil {
		return nil, err
	}
	return listOf(m, "Upload"), nil
}
