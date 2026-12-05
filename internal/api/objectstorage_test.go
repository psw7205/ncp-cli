package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// s3Harness 는 받은 요청의 **전송된 문자열**(path·query·헤더)로 서명을 다시 계산한다. 클라이언트가
// 서명한 문자열과 URL 로 나간 문자열이 한 글자라도 다르면 여기서 걸린다 — 실서버에서는 그것이
// SignatureDoesNotMatch 가 되고 키 오류와 구분되지 않는다.
type s3Harness struct {
	t     *testing.T
	srv   *httptest.Server
	calls []s3Call
}

type s3Call struct {
	Method, URI, Body string
	Header            http.Header
}

type s3Stub struct {
	status int
	header map[string]string
	body   string
}

var authPattern = regexp.MustCompile(`^AWS4-HMAC-SHA256 Credential=([^/]+)/(\d{8})/([^/]+)/s3/aws4_request,SignedHeaders=([^,]+),Signature=([0-9a-f]{64})$`)

func newS3Harness(t *testing.T, stubs ...s3Stub) (*s3Harness, *ObjectStorage) {
	t.Helper()
	h := &s3Harness{t: t}
	next := 0
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.calls = append(h.calls, s3Call{Method: r.Method, URI: r.RequestURI, Body: string(body), Header: r.Header.Clone()})
		h.verify(r)
		if next >= len(stubs) {
			t.Errorf("준비된 응답보다 요청이 많다: %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		s := stubs[next]
		next++
		for k, v := range s.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(s.status)
		io.WriteString(w, s.body)
	}))
	t.Cleanup(h.srv.Close)

	c, err := NewClient(publicSite, harnessAccessKey, harnessSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	s := newObjectStorage(c, h.srv.URL, "kr-standard")
	s.now = func() time.Time { return time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC) }
	return h, s
}

func (h *s3Harness) verify(r *http.Request) {
	m := authPattern.FindStringSubmatch(r.Header.Get("Authorization"))
	if m == nil {
		h.t.Errorf("Authorization 형식: %q", r.Header.Get("Authorization"))
		return
	}
	if m[1] != harnessAccessKey || m[3] != "kr-standard" {
		h.t.Errorf("credential scope: %v", m[1:4])
	}
	headers := map[string]string{}
	for _, name := range strings.Split(m[4], ";") {
		if name == "host" {
			headers[name] = r.Host
		} else {
			headers[name] = r.Header.Get(name)
		}
	}
	path, query, _ := strings.Cut(r.RequestURI, "?")
	at, _ := time.Parse(amzDateLayout, r.Header.Get("x-amz-date"))
	want := signV4(sigV4Request{
		Method: r.Method, Path: path, Query: query, Headers: headers,
		PayloadHash: r.Header.Get("x-amz-content-sha256"),
	}, at, "kr-standard", harnessAccessKey, harnessSecretKey)
	if got := r.Header.Get("Authorization"); got != want {
		h.t.Errorf("서명이 전송된 요청과 어긋난다: %s %s", r.Method, r.RequestURI)
	}
}

func (h *s3Harness) wantURIs(want ...string) {
	h.t.Helper()
	got := make([]string, 0, len(h.calls))
	for _, c := range h.calls {
		got = append(got, c.Method+" "+c.URI)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		h.t.Errorf("요청:\n  got  %q\n  want %q", got, want)
	}
}

func xmlOK(body string) s3Stub {
	return s3Stub{status: 200, header: map[string]string{"Content-Type": "application/xml"}, body: body}
}

func TestObjectStorageRegionEndpoint(t *testing.T) {
	c, _ := NewClient(publicSite, "a", "b")
	for region, want := range map[string][2]string{
		"KR":  {"https://kr.object.ncloudstorage.com", "kr-standard"},
		"JPN": {"https://jp.object.ncpstorage.com", "jp-standard"},
	} {
		s, err := NewObjectStorage(c, region)
		if err != nil || s.endpoint != want[0] || s.region != want[1] {
			t.Errorf("NewObjectStorage(%q) = %v, %v; want %v", region, s, err, want)
		}
	}
	_, err := NewObjectStorage(c, "XX")
	wantErr(t, err, "Object Storage 미지원 리전 'XX' — 지원: KR, USWN, SGN, JPN, DEN")
}

// 키에는 공백·괄호·작은따옴표·한글·'&'·'=' 가 들어간다. 서명과 URL 이 같은 문자열이어야 하고,
// '/' 는 키 안에서 그대로, prefix 쿼리 안에서는 인코딩된다.
func TestObjectStorageSignsWhatItSends(t *testing.T) {
	h, s := newS3Harness(t,
		s3Stub{status: 200, header: map[string]string{"Content-Length": "0", "ETag": `"e"`}},
		xmlOK(`<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`),
	)
	if _, err := s.Head(t.Context(), "logs", "dir/file (1)'s 로그&=+.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(t.Context(), "logs", "My Folder/", "a b"); err != nil {
		t.Fatal(err)
	}
	h.wantURIs(
		"HEAD /logs/dir/file%20%281%29%27s%20%EB%A1%9C%EA%B7%B8%26%3D%2B.txt",
		"GET /logs?delimiter=%2F&marker=a%20b&max-keys=1000&prefix=My%20Folder%2F",
	)
}

// 범용 S3 도구가 NCP 에서 깨지는 지점이다 — 길이를 모르는 chunked 본문과 체크섬 헤더를 보내지 않는다.
func TestObjectStoragePutSendsLengthWithoutChecksum(t *testing.T) {
	h, s := newS3Harness(t, s3Stub{status: 200, header: map[string]string{"ETag": `"abc"`}})

	etag, err := s.Put(t.Context(), "logs", "a.json", strings.NewReader(`{"a":1}`), 7, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if etag != "abc" {
		t.Errorf("etag = %q", etag)
	}
	c := h.calls[0]
	if c.Body != `{"a":1}` || c.Header.Get("Content-Length") != "7" || c.Header.Get("Content-Type") != "application/json" {
		t.Errorf("본문·헤더: %q %v", c.Body, c.Header)
	}
	if c.Header.Get("x-amz-content-sha256") != unsignedPayload {
		t.Errorf("x-amz-content-sha256 = %q", c.Header.Get("x-amz-content-sha256"))
	}
	for name := range c.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-amz-checksum") || strings.EqualFold(name, "Transfer-Encoding") {
			t.Errorf("보내지 말아야 할 헤더: %s", name)
		}
	}
}

// 빈 본문도 길이 0 으로 보낸다 — ContentLength 0 + 본문은 net/http 가 chunked 로 바꾼다.
func TestObjectStoragePutEmptyBody(t *testing.T) {
	h, s := newS3Harness(t, s3Stub{status: 200})

	if _, err := s.Put(t.Context(), "logs", "empty", bytes.NewReader(nil), 0, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if got := h.calls[0].Header.Get("Content-Length"); got != "0" {
		t.Errorf("Content-Length = %q", got)
	}
}

// 오브젝트가 하나인 목록과 여럿인 목록의 모양이 같아야 한다. 빈 목록은 원소가 없어도 키가 있다.
func TestDecodeXMLListShapes(t *testing.T) {
	m, err := decodeXML(strings.NewReader(`<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>logs</Name><Prefix></Prefix><IsTruncated>false</IsTruncated>
  <Contents><Key> spaced key </Key><ETag>&quot;abc&quot;</ETag><Size>12</Size></Contents>
</ListBucketResult>`))
	if err != nil {
		t.Fatal(err)
	}
	m = listOf(m, "Contents", "CommonPrefixes")
	b, _ := json.Marshal(m)
	want := `{"CommonPrefixes":[],"Contents":[{"ETag":"\"abc\"","Key":" spaced key ","Size":"12"}],"IsTruncated":"false","Name":"logs","Prefix":""}`
	if string(b) != want {
		t.Errorf("\n  got  %s\n  want %s", b, want)
	}
}

// ACL 의 Grantee 는 사용자·그룹을 속성(xsi:type)으로만 구분한다. 속성을 버리면 공개 여부가 안 보인다.
func TestDecodeXMLKeepsAttributes(t *testing.T) {
	m, err := decodeXML(strings.NewReader(`<AccessControlPolicy><AccessControlList><Grant>
<Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>http://acs.amazonaws.com/groups/global/AllUsers</URI></Grantee>
<Permission>READ</Permission></Grant></AccessControlList></AccessControlPolicy>`))
	if err != nil {
		t.Fatal(err)
	}
	g := Objs(m, "AccessControlList", "Grant")
	if len(g) != 1 || Str(g[0], "Grantee", "@type") != "Group" || Str(g[0], "Permission") != "READ" {
		t.Errorf("got %v", m)
	}
}

// V1 은 delimiter 없이 잘린 목록에 NextMarker 를 주지 않는다. 마지막 키가 다음 시작점이다.
func TestObjectStorageListNextMarkerFallback(t *testing.T) {
	_, s := newS3Harness(t, xmlOK(`<ListBucketResult><IsTruncated>true</IsTruncated>
<Contents><Key>a/2</Key></Contents><Contents><Key>a/1</Key></Contents>
<CommonPrefixes><Prefix>a/3/</Prefix></CommonPrefixes></ListBucketResult>`))

	m, err := s.List(t.Context(), "logs", "a/", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := Str(m, "NextMarker"); got != "a/3/" {
		t.Errorf("NextMarker = %q", got)
	}
}

// S3 에러 문장만으로는 키·권한·리전 중 어느 축이 틀렸는지 안 보인다. 코드별로 확인 지점을 붙인다.
func TestObjectStorageErrors(t *testing.T) {
	_, s := newS3Harness(t,
		s3Stub{status: 403, body: `<Error><Code>SignatureDoesNotMatch</Code><Message>The request signature we calculated does not match.</Message></Error>`},
		s3Stub{status: 404},
		s3Stub{status: 500, body: "gateway down"},
	)

	_, err := s.Buckets(t.Context())
	wantErr(t, err, "API error — SignatureDoesNotMatch / The request signature we calculated does not match. / 서명 불일치 — NCLOUD_SECRET_KEY")
	_, err = s.Head(t.Context(), "logs", "nope")
	wantErr(t, err, "API error — NotFound / 버킷 또는 오브젝트가 없다")
	_, err = s.Buckets(t.Context())
	wantErr(t, err, "HTTP 500 — gateway down")
}

// S3 는 없는 키의 DELETE 에도 204 를 준다. 오타를 성공으로 보고하지 않도록 HEAD 가 먼저 막는다.
func TestObjectStorageDeleteRequiresExisting(t *testing.T) {
	h, s := newS3Harness(t, s3Stub{status: 404})

	err := s.Delete(t.Context(), "logs", "typo.txt")
	wantErr(t, err, "NotFound")
	h.wantURIs("HEAD /logs/typo.txt")
}

func TestObjectStorageCORSMissingIsEmpty(t *testing.T) {
	h, s := newS3Harness(t, s3Stub{status: 404, body: `<Error><Code>NoSuchCORSConfiguration</Code><Message>The CORS configuration does not exist</Message></Error>`})

	rules, err := s.CORS(t.Context(), "logs")
	if err != nil || len(rules) != 0 {
		t.Fatalf("rules = %v, err = %v", rules, err)
	}
	h.wantURIs("GET /logs?cors=")
}

// `Content-Encoding: gzip` 으로 저장된 오브젝트는 저장된 바이트 그대로 받아야 한다. 기본 Transport 는
// 이를 몰래 풀어 다른 파일을 만든다.
func TestObjectStorageGetKeepsGzipBytes(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte("hello"))
	zw.Close()
	stored := gz.String()
	h, s := newS3Harness(t, s3Stub{status: 200, header: map[string]string{"Content-Encoding": "gzip"}, body: stored})

	var got bytes.Buffer
	if _, _, err := s.Get(t.Context(), "logs", "a.txt.gz", &got); err != nil {
		t.Fatal(err)
	}
	if got.String() != stored {
		t.Errorf("받은 바이트가 저장된 것과 다르다: %q", got.String())
	}
	if ae := h.calls[0].Header.Get("Accept-Encoding"); ae != "" {
		t.Errorf("Accept-Encoding = %q", ae)
	}
}
