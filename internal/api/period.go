// 통계·로그·청구 계열이 공유하는 기간 표기.

package api

import "time"

const Day = 24 * time.Hour

// ISOSeconds 는 초 단위 UTC ISO 8601 이다. Global Edge 통계는 밀리초가 붙은 값을 받지만, 사람이
// 읽는 기간 표기와 서버에 넘기는 값을 같은 문자열로 맞춘다.
func ISOSeconds(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
