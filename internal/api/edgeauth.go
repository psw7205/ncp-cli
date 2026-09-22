// Signed URL 토큰 — 엣지 인증(edgeAuth)의 SIGNED_URL 은 Akamai EdgeAuth 규격이다.
// NCP 가이드가 토큰 생성 SDK 로 akamai/EdgeAuth-Token-* 저장소를 그대로 가리키고, 이 구현은
// 그 공식 구현의 출력과 골든 벡터로 대조해 고정했다.
//
// **가이드의 예시 토큰은 재현되지 않는다.** 가이드가 지목한 그 SDK 에 가이드가 적은 키·시각·
// ACL 을 그대로 넣어도 hmac 이 다르게 나온다. 예시에 맞추려고 구현을 비틀지 말 것 — 기준은 SDK 다.
//
// 실물 확인: 이 구현으로 만든 토큰을 붙이면 엣지가 통과시켜 오리진까지 가고(404 NoSuchKey),
// 빼면 엣지가 막는다(403). 규격 추정이 아니라 확인된 동작이다.

package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

var errTokenKey = errors.New("토큰 키는 짝수 길이 hex 여야 한다 — 엣지 인증 설정의 Token Key 를 그대로 넣을 것")

// AssertTokenKey — 틀린 키로 만든 토큰은 전량 403 이고 서명 오류와 구분되지 않는다.
// 조용히 통과시키지 않는다.
func AssertTokenKey(key string) error {
	if key == "" || len(key)%2 != 0 {
		return errTokenKey
	}
	if _, err := hex.DecodeString(key); err != nil {
		return errTokenKey
	}
	return nil
}

// SignToken — 필드 순서와 '~' 구분자가 서명 입력을 결정한다. hmac 은 해시 대상에서 빠진 뒤
// 맨 뒤에 붙는다. ACL 이 여러 개면 '!' 로 잇는다 (Akamai 의 acl_delimiter).
//
// startTime 0 은 st 필드를 통째로 생략한다 — 빈 필드를 남기는 게 아니다.
func SignToken(key string, endTime int64, acl []string, startTime int64) (string, error) {
	if err := AssertTokenKey(key); err != nil {
		return "", err
	}
	if len(acl) == 0 {
		return "", errors.New("acl 이 필요하다")
	}

	var fields []string
	if startTime != 0 {
		fields = append(fields, fmt.Sprintf("st=%d", startTime))
	}
	fields = append(fields, fmt.Sprintf("exp=%d", endTime))
	fields = append(fields, "acl="+strings.Join(acl, "!"))

	raw, err := hex.DecodeString(key)
	if err != nil {
		return "", errTokenKey
	}
	mac := hmac.New(sha256.New, raw)
	mac.Write([]byte(strings.Join(fields, "~")))

	return strings.Join(fields, "~") + "~hmac=" + hex.EncodeToString(mac.Sum(nil)), nil
}
