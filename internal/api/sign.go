// NCP signature v2 서명.
//
// `*.apigw.ntruss.com` 계열은 서비스가 달라도 인증 규약이 동일하다:
//
//	서명   HmacSHA256("{METHOD} {path+query}\n{timestamp}\n{accessKey}") → base64
//	헤더   x-ncp-apigw-timestamp / x-ncp-iam-access-key / x-ncp-apigw-signature-v2
//
// 경계: Object Storage 는 apigw 가 아니라 S3 호환 엔드포인트라 SigV4(sigv4.go)를 쓴다. 여기 얹지 말 것.
// 자세한 규약과 서비스별 host 는 docs/auth.md 참조.

package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

// Sign 의 pathWithQuery 는 실제 요청 URL 과 바이트 단위로 일치해야 한다 — 쿼리 파라미터
// 순서까지. 순서만 달라도 서명이 완전히 바뀌고 API Gateway 가 401 로 거부한다.
//
// url.Values.Encode() 는 키를 알파벳 정렬하고 값을 재인코딩한다. 이 경로에 쓰면 서명과 URL 이
// 갈라지는데, 증상이 자격증명 오류와 구분되지 않는다. path+query 는 문자열로만 다룬다.
func Sign(method, pathWithQuery, timestamp, accessKey, secretKey string) string {
	mac := hmac.New(sha256.New, []byte(secretKey))
	fmt.Fprintf(mac, "%s %s\n%s\n%s", method, pathWithQuery, timestamp, accessKey)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// JS encodeURIComponent 가 인코딩하지 않는 문자들.
const uriUnreserved = "-_.!~*'()"

// encodeURIComponent 는 JS 동명 함수와 바이트 단위로 같은 결과를 낸다.
// url.QueryEscape 는 공백을 '+' 로 바꾸고 `!~*'()` 를 인코딩하며, url.PathEscape 는 '&' 와 '='
// 를 그대로 둔다 — 서명 입력이 곧 URL 이라 근사치를 쓰면 조용한 401 이 된다.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			strings.IndexByte(uriUnreserved, c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
