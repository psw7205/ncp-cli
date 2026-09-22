// 이름→ID 해석의 공통부.
//
// NCP 의 어느 서비스에도 이름으로 조회하는 엔드포인트가 없어 목록을 훑어야 한다. ID 판별
// 정규식과 목록 소스는 서비스마다 다르지만, "0개면 없음 안내, 2개 이상이면 ID 로 지정하라"
// 는 판정과 문장은 같다.
//
// 동명 중 첫 번째를 조용히 고르면 어느 리소스를 바꿨는지 모르는 채로 쓰기가 성공한다.
// 그것이 최악의 결과이므로 거부가 기본이고, 이름 중복 생성이 불가한 리소스만 First 로 푼다.

package api

import (
	"fmt"
	"strings"
)

type RefSpec struct {
	Kind    string                      // 에러 문장의 주어 — "secret" / "edge" / "cluster" / "policy"
	Hint    string                      // 없을 때 안내할 확인 명령
	NameKey string                      // 이름 필드
	IDKey   string                      // 중복 목록에 찍을 식별자 필드
	IDLabel string                      // 중복 시 "무엇으로 지정할 것" 인지
	Detail  func(map[string]any) string // 중복 목록 각 줄의 꼬리
	First   bool                        // 이름 중복 생성이 불가한 리소스 — 매치가 0 또는 1개다
}

func PickOne(ref string, items []map[string]any, s RefSpec) (map[string]any, error) {
	var matches []map[string]any
	for _, it := range items {
		if Str(it, s.NameKey) == ref {
			matches = append(matches, it)
		}
	}

	if len(matches) == 0 {
		return nil, fmt.Errorf("%s '%s' 없음 — %s", s.Kind, ref, s.Hint)
	}
	if len(matches) > 1 && !s.First {
		var lines strings.Builder
		for _, m := range matches {
			fmt.Fprintf(&lines, "\n  %s %s", Str(m, s.IDKey), s.Detail(m))
		}
		return nil, fmt.Errorf("%s '%s' 가 %d개 — %s 로 지정할 것:%s",
			s.Kind, ref, len(matches), s.IDLabel, lines.String())
	}
	return matches[0], nil
}
