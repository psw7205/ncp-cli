// 사람용 출력 헬퍼. 서비스마다 반복되는 관용구를 한 곳에 둔다.

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"ncp-cli/internal/api"
)

// rows 는 키를 고정 폭으로 패딩한 `key   value` 형태의 상세 출력이다. 패딩 폭은 서비스마다
// 다르고 통일하지 않는다.
//
// 키는 전부 ASCII 다. 한글이 섞인 문자열에 %-Ns 를 쓰면 바이트를 세므로 정렬이 어긋난다.
type rows struct {
	w     io.Writer
	width int
}

func (r rows) put(key, value string) {
	fmt.Fprintf(r.w, "%-*s%s\n", r.width, key, value)
}

func (r rows) putf(key, format string, a ...any) {
	r.put(key, fmt.Sprintf(format, a...))
}

// dash 는 누락·null 만 '-' 로 바꾸고 빈 문자열은 빈 문자열로 남긴다.
func dash(m map[string]any, path ...string) string {
	if api.At(m, path...) == nil {
		return "-"
	}
	return api.Str(m, path...)
}

// joinOrDash 는 목록을 ', ' 로 잇고, 비면 '-' 를 준다.
func joinOrDash(list []string) string {
	if s := strings.Join(list, ", "); s != "" {
		return s
	}
	return "-"
}

func yn(v bool) string {
	if v {
		return "Y"
	}
	return "N"
}

func activeWord(v bool) string {
	if v {
		return "active"
	}
	return "inactive"
}

// orDash 는 빈 문자열을 '-' 로 바꾼다.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// compactJSON 은 들여쓰기 없이, HTML escape 없이 직렬화한다.
func compactJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}

// tsISO 는 Unix ms 를 ISO 문자열로 만든다. registerDate / updateDate / nextRotationDate /
// expectedDestroyDate 전부 ms 다. Date#toISOString 은 소수 세 자리를 항상 찍는다.
func tsISO(m map[string]any, path ...string) string {
	ms, err := strconv.ParseInt(api.Str(m, path...), 10, 64)
	if err != nil || ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}
