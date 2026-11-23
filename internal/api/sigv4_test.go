package api

import (
	"testing"
	"time"
)

// AWS 가 공개한 SigV4 예시 네 개를 골든 벡터로 고정한다. 출처는 sigv4.go 머리의 규약 문서
// §Examples: Signature Calculations 다 — 기억으로 옮기지 않고 문서에서 그대로 가져왔다.
func TestSignV4AWSExamples(t *testing.T) {
	const (
		accessKey = "AKIAIOSFODNN7EXAMPLE"
		secretKey = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
		host      = "examplebucket.s3.amazonaws.com"
		scope     = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,"
	)
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name string
		req  sigV4Request
		want string
	}{
		{
			name: "GET Object",
			req: sigV4Request{Method: "GET", Path: "/" + uriEncode("test.txt", false), PayloadHash: emptyPayloadHash,
				Headers: map[string]string{
					"host": host, "range": "bytes=0-9",
					"x-amz-content-sha256": emptyPayloadHash, "x-amz-date": "20130524T000000Z",
				}},
			want: scope + "SignedHeaders=host;range;x-amz-content-sha256;x-amz-date," +
				"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
		},
		{
			// '$' 를 인코딩하는지 본다 — 키에 쓰일 수 있는 예약 문자다.
			name: "PUT Object",
			req: sigV4Request{Method: "PUT", Path: "/" + uriEncode("test$file.text", false),
				PayloadHash: "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
				Headers: map[string]string{
					"date": "Fri, 24 May 2013 00:00:00 GMT", "host": host,
					"x-amz-content-sha256": "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
					"x-amz-date":           "20130524T000000Z", "x-amz-storage-class": "REDUCED_REDUNDANCY",
				}},
			want: scope + "SignedHeaders=date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class," +
				"Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
		},
		{
			// 하위 리소스는 값이 빈 문자열이다.
			name: "GET Bucket Lifecycle",
			req: sigV4Request{Method: "GET", Path: "/", Query: canonicalQuery([][2]string{{"lifecycle", ""}}),
				PayloadHash: emptyPayloadHash,
				Headers: map[string]string{
					"host": host, "x-amz-content-sha256": emptyPayloadHash, "x-amz-date": "20130524T000000Z",
				}},
			want: scope + "SignedHeaders=host;x-amz-content-sha256;x-amz-date," +
				"Signature=fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543",
		},
		{
			// 쿼리는 키 순으로 정렬한다 — 넘긴 순서가 거꾸로여도 같은 서명이어야 한다.
			name: "GET Bucket (List Objects)",
			req: sigV4Request{Method: "GET", Path: "/", Query: canonicalQuery([][2]string{{"prefix", "J"}, {"max-keys", "2"}}),
				PayloadHash: emptyPayloadHash,
				Headers: map[string]string{
					"host": host, "x-amz-content-sha256": emptyPayloadHash, "x-amz-date": "20130524T000000Z",
				}},
			want: scope + "SignedHeaders=host;x-amz-content-sha256;x-amz-date," +
				"Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7",
		},
	} {
		if got := signV4(tc.req, at, "us-east-1", accessKey, secretKey); got != tc.want {
			t.Errorf("%s:\n  got  %s\n  want %s", tc.name, got, tc.want)
		}
	}
}

// encodeURIComponent 와 비예약 문자 집합이 다르다. 그쪽을 재사용하면 `(`·`'` 가 든 키가 401 대신
// SignatureDoesNotMatch 로 죽는다.
func TestURIEncode(t *testing.T) {
	for _, tc := range []struct {
		in          string
		encodeSlash bool
		want        string
	}{
		{"a b+c", false, "a%20b%2Bc"},
		{"dir/file (1)'s*!.txt", false, "dir/file%20%281%29%27s%2A%21.txt"},
		{"dir/file", true, "dir%2Ffile"},
		{"로그~_-.", false, "%EB%A1%9C%EA%B7%B8~_-."},
		{"a&b=c?d#e%", false, "a%26b%3Dc%3Fd%23e%25"},
	} {
		if got := uriEncode(tc.in, tc.encodeSlash); got != tc.want {
			t.Errorf("uriEncode(%q, %v) = %q, want %q", tc.in, tc.encodeSlash, got, tc.want)
		}
	}
}

func TestCanonicalQuerySortsByKeyNotPair(t *testing.T) {
	got := canonicalQuery([][2]string{{"a-b", "1"}, {"a", "2"}, {"prefix", "logs/2026 11"}})
	if want := "a=2&a-b=1&prefix=logs%2F2026%2011"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
