// AWS Signature Version 4 — Object Storage(S3 호환) 전용 서명.
//
// apigw 의 signature v2(sign.go)와 체계가 달라 이 파일 하나에 따로 둔다:
//
//	canonical  METHOD \n URI \n QUERY \n HEADERS \n SIGNED-HEADERS \n PAYLOAD-HASH
//	string     AWS4-HMAC-SHA256 \n {yyyymmddThhmmssZ} \n {yyyymmdd}/{region}/s3/aws4_request \n hex(sha256(canonical))
//	key        HMAC 체인 "AWS4"+secret → date → region → "s3" → "aws4_request"
//
// sign.go 와 같은 원칙을 따른다 — 서명 입력(URI·QUERY)과 요청 URL 은 같은 문자열 하나에서
// 나와야 한다. 근사 인코딩을 쓰면 SignatureDoesNotMatch 가 되고 증상이 키 오류와 구분되지 않는다.
//
// 규약: https://docs.aws.amazon.com/AmazonS3/latest/developerguide/sig-v4-header-based-auth.html

package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	sigV4Algorithm   = "AWS4-HMAC-SHA256"
	emptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	// 본문을 해시하지 않는 선언이다. 업로드 파일을 두 번 읽지 않으려고 쓴다 — NCP 문서의 예시도 이 값이다.
	unsignedPayload = "UNSIGNED-PAYLOAD"
	amzDateLayout   = "20060102T150405Z"
)

type sigV4Request struct {
	Method string
	// Path 와 Query 는 이미 canonical 형태(인코딩·정렬 완료)여야 하고 요청 URL 에 그대로 쓰인다.
	Path  string
	Query string
	// Headers 는 서명에 넣을 헤더다. 이름은 소문자로 준다.
	Headers     map[string]string
	PayloadHash string
}

// signV4 는 Authorization 헤더 값을 준다.
func signV4(r sigV4Request, t time.Time, region, accessKey, secretKey string) string {
	t = t.UTC()
	date := t.Format("20060102")

	names := make([]string, 0, len(r.Headers))
	for name := range r.Headers {
		names = append(names, name)
	}
	slices.Sort(names)
	var headers strings.Builder
	for _, name := range names {
		headers.WriteString(name + ":" + strings.TrimSpace(r.Headers[name]) + "\n")
	}
	signed := strings.Join(names, ";")

	canonical := strings.Join([]string{r.Method, r.Path, r.Query, headers.String(), signed, r.PayloadHash}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(canonical))
	toSign := strings.Join([]string{sigV4Algorithm, t.Format(amzDateLayout), scope, hex.EncodeToString(sum[:])}, "\n")

	key := hmacSHA256([]byte("AWS4"+secretKey), date)
	for _, part := range []string{region, "s3", "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	signature := hex.EncodeToString(hmacSHA256(key, toSign))

	return fmt.Sprintf("%s Credential=%s/%s,SignedHeaders=%s,Signature=%s", sigV4Algorithm, accessKey, scope, signed, signature)
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

// uriEncode 는 SigV4 의 UriEncode 다. encodeURIComponent(sign.go)와 비예약 문자 집합이 다르다 —
// 여기서는 `!*'()` 도 인코딩한다. '/' 는 오브젝트 키 안에서만 그대로 둔다.
func uriEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '.', c == '_', c == '~':
			b.WriteByte(c)
		case c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// canonicalQuery 는 키·값을 각각 인코딩한 뒤 인코딩된 키 순으로 정렬해 잇는다. 하위 리소스
// (`?acl`)는 값이 빈 문자열이라 `acl=` 가 된다 — 요청 URL 에도 이 문자열을 그대로 쓴다.
//
// "k=v" 문자열째로 정렬하면 안 된다 — '=' 가 '-' 보다 뒤라 `a-b` 가 `a` 앞에 온다.
func canonicalQuery(params [][2]string) string {
	enc := make([][2]string, 0, len(params))
	for _, p := range params {
		enc = append(enc, [2]string{uriEncode(p[0], true), uriEncode(p[1], true)})
	}
	slices.SortFunc(enc, func(a, b [2]string) int {
		if c := strings.Compare(a[0], b[0]); c != 0 {
			return c
		}
		return strings.Compare(a[1], b[1])
	})
	pairs := make([]string, len(enc))
	for i, p := range enc {
		pairs[i] = p[0] + "=" + p[1]
	}
	return strings.Join(pairs, "&")
}
