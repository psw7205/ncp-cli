// 커맨드 출력 한 곳. 사람용 텍스트와 `--json` 페이로드를 이 함수 한 번으로 낸다.
//
// data 에는 사람용 출력이 일부러 감춘 값(엣지의 tokenKey, 시크릿의 암호화된 값, 서브 계정의
// 자동 생성 비밀번호)을 담지 않는다. Emit 은 받은 것을 그대로 직렬화하므로, 억제는 호출 전에
// 끝나 있어야 한다.
//
// 다음 명령 안내나 경고는 render 안이나 stderr 로 둔다 — stdout 에 섞이면 JSON 이 깨진다.

package output

import (
	"encoding/json"
	"io"
)

func Emit(w io.Writer, jsonMode bool, data any, render func(io.Writer)) error {
	if !jsonMode {
		render(w)
		return nil
	}
	enc := json.NewEncoder(w)
	// 켜 두면 <, >, & 가 유니코드 이스케이프로 바뀌어 시크릿 값이 --json 출력에서 변형된다.
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(data)
}
