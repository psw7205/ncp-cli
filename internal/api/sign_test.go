package api

import "testing"

// 서명 골든 벡터를 고정한다. 서명이 어긋나면 apigw 가 401 을
// 주는데 증상이 자격증명 오류와 구분되지 않으므로, 여기가 유일한 사전 방어선이다.

const (
	testAccessKey = "ACCESSKEY"
	testSecretKey = "SECRETKEY"
	testTimestamp = "1700000000000"
	testPath      = "/vpc/v2/getVpcList?regionCode=KR&responseFormatType=json"
)

func TestSignGoldenVector(t *testing.T) {
	got := Sign("GET", testPath, testTimestamp, testAccessKey, testSecretKey)
	want := "XrbBokypRLrGa4fZjftAneuVwdtkAWq//mABw4HzZKQ="
	if got != want {
		t.Fatalf("Sign() = %q, want %q", got, want)
	}
}

func TestSignMethodChangesSignature(t *testing.T) {
	got := Sign("POST", testPath, testTimestamp, testAccessKey, testSecretKey)
	want := "T6YJ6WwpB+hl18gsRlH1HMxIGow7NznwIv1Y3KbRC4s="
	if got != want {
		t.Fatalf("Sign(POST) = %q, want %q", got, want)
	}
}

// 이 repo 최대의 함정: 의미상 동일한 요청이라도 쿼리 순서가 다르면 서명이 완전히 달라진다.
// url.Values.Encode() 를 서명 경로에 끼우면 여기서 깨진다.
func TestSignQueryOrderChangesSignature(t *testing.T) {
	reordered := Sign("GET", "/vpc/v2/getVpcList?responseFormatType=json&regionCode=KR",
		testTimestamp, testAccessKey, testSecretKey)
	want := "/kkhX+aWSR0OdmQJht4CG41bt5ry2cmEnIOIhCLsz4I="
	if reordered != want {
		t.Fatalf("reordered = %q, want %q", reordered, want)
	}
	if reordered == Sign("GET", testPath, testTimestamp, testAccessKey, testSecretKey) {
		t.Fatal("쿼리 순서가 달라도 서명이 같다")
	}
}

// Secret Manager 의 격리 키·일본 리전 엔드포인트는 host 에 path 가 붙는다. 그 prefix 가
// 서명 입력에 **포함된다**는 것이 secret 모듈의 핵심 불변식이다.
func TestSignIncludesBasePath(t *testing.T) {
	withBase := Sign("GET", "/secretmanager/api/v1/secrets?pageNo=1", testTimestamp, testAccessKey, testSecretKey)
	without := Sign("GET", "/api/v1/secrets?pageNo=1", testTimestamp, testAccessKey, testSecretKey)

	if want := "FH1phvOzu7zkXDhre+/QbmYxUH0pxR0yiNjYmWbqTd4="; withBase != want {
		t.Errorf("withBase = %q, want %q", withBase, want)
	}
	if want := "vRMFx0Ldal4pRvzyVNsx1FEPT/9W9rZFyCAOQ2S+BYI="; without != want {
		t.Errorf("without = %q, want %q", without, want)
	}
	if withBase == without {
		t.Fatal("basePath 가 서명 입력에서 빠졌다")
	}
}

// url.QueryEscape 는 공백을 '+' 로, `!~*'()` 를 퍼센트 인코딩한다. url.PathEscape 는 '&' 를
// 그대로 둔다. 어느 쪽도 encodeURIComponent 가 아니다.
func TestEncodeURIComponent(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"KR", "KR"},
		{"KR&x=1", "KR%26x%3D1"},
		{"KVM&x=1", "KVM%26x%3D1"},
		{"a b", "a%20b"},
		{"-_.!~*'()", "-_.!~*'()"},
		{"a/b?c#d", "a%2Fb%3Fc%23d"},
		{"a+b", "a%2Bb"},
		{"한", "%ED%95%9C"},
		{"", ""},
	} {
		if got := encodeURIComponent(tc.in); got != tc.want {
			t.Errorf("encodeURIComponent(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
