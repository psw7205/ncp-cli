// Cloud Functions — signature v2 계열, 래퍼 없는 REST. 성공 응답은 `{ content: ... }` 한 겹이고
// 실패는 4xx + apigw 공통 `{ error: { errorCode, message, details } }` 라 checkEnvelope 로 충분하다.
//
// 리전이 host 에 박힌다 — KR 무표기, 싱가포르 `sg-`, 일본 `jp-`. 사이트마다 base path 와 platform
// 파라미터도 다르다(공공은 `/api/v2`, platform 없음). 표는 site.go 의 functions 다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/compute-cloudfunctions

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	functionsTimeout = 20 * time.Second

	// FunctionsInvokeWaitMs — 실행 API 는 액션이 끝날 때까지 응답을 붙잡는다(서버 기본 60초).
	// Client 의 30초 타임아웃이 먼저 끊으면 activationId 도 못 받으므로 서버가 먼저 놓게 한다.
	FunctionsInvokeWaitMs = 25000

	// FunctionsActivationPage — 실행 이력은 cron 트리거 하나로도 한 달에 수만 건이 된다.
	// 전량을 모으지 않고 최근 한 페이지만 본다.
	FunctionsActivationPage = 50
)

type Functions struct {
	c    *Client
	host string
}

func NewFunctions(c *Client, region string) (*Functions, error) {
	host, err := c.site.functions.hosts.pick("Cloud Functions", region)
	if err != nil {
		return nil, err
	}
	return &Functions{c: c, host: host}, nil
}

// ActionRef 는 패키지에 속하지 않은 액션을 패키지 이름 '-' 로 가리킨다 — URI 의 규약이다.
type ActionRef struct {
	Package string
	Name    string
}

func (r ActionRef) String() string {
	if r.Package == "-" {
		return r.Name
	}
	return r.Package + "/" + r.Name
}

// ParseActionRef 는 `action` 또는 `package/action` 을 받는다. '-' 는 인자 자리에서 stdin 을
// 뜻하므로 사용자가 직접 쓰게 하지 않는다.
func ParseActionRef(s string) (ActionRef, error) {
	pkg, name, ok := strings.Cut(s, "/")
	if !ok {
		pkg, name = "-", s
	}
	if pkg == "" || name == "" || strings.Contains(name, "/") {
		return ActionRef{}, fmt.Errorf("action 은 'action' 또는 'package/action' 이다: '%s'", s)
	}
	return ActionRef{Package: pkg, Name: name}, nil
}

func (r ActionRef) path() string {
	return "/packages/" + encodeURIComponent(r.Package) + "/actions/" + encodeURIComponent(r.Name)
}

// call 의 query 는 앞 구분자 없는 "a=1&b=2" 다. '?' 와 '&' 는 사이트의 platform 유무에 따라 target 이 정한다.
// base 와 platform 은 호출 시점에 사이트 표에서 읽는다 — host 만 덮은 테스트 구조체도 사이트 규약을 쓴다.
func (s *Functions) call(ctx context.Context, method, path, query string, body any, timeout time.Duration) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, method, s.c.site.functions.target(path, query), body)
	if err != nil {
		return nil, err
	}
	if err := checkEnvelope(r); err != nil {
		var apiErr *APIError
		if note := s.c.site.functions.platformNote; note != "" && errors.As(err, &apiErr) && apiErr.Details == "invalid platform type" {
			return nil, fmt.Errorf("%w — %s", err, note)
		}
		return nil, err
	}
	m, ok := r.JSON.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("응답이 객체가 아니다: %s", truncate(r.Text, 200))
	}
	return m["content"], nil
}

func (s *Functions) get(ctx context.Context, path, query string) (any, error) {
	return s.call(ctx, "GET", path, query, nil, functionsTimeout)
}

func (s *Functions) getObj(ctx context.Context, path, query string) (map[string]any, error) {
	v, err := s.get(ctx, path, query)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("content 가 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

func (s *Functions) Packages(ctx context.Context) ([]map[string]any, error) {
	v, err := s.get(ctx, "/packages", "")
	if err != nil {
		return nil, err
	}
	return AsObjs(v), nil
}

func (s *Functions) Package(ctx context.Context, name string) (map[string]any, error) {
	d, err := s.getObj(ctx, "/packages/"+encodeURIComponent(name), "")
	if err != nil {
		return nil, err
	}
	return WithoutFunctionSecrets(d), nil
}

func (s *Functions) Actions(ctx context.Context, pkg string) ([]map[string]any, error) {
	d, err := s.getObj(ctx, "/packages/"+encodeURIComponent(pkg)+"/actions", "")
	if err != nil {
		return nil, err
	}
	return Objs(d, "actions"), nil
}

// AllActions 는 패키지 없는 액션('-')과 모든 패키지의 액션을 모은다. 목록 API 가 패키지 단위라
// 원소에 소속 패키지가 없으므로 `package` 를 붙인다.
func (s *Functions) AllActions(ctx context.Context) ([]map[string]any, error) {
	pkgs, err := s.Packages(ctx)
	if err != nil {
		return nil, err
	}
	names := []string{"-"}
	for _, p := range pkgs {
		names = append(names, Str(p, "name"))
	}
	out := []map[string]any{}
	for _, pkg := range names {
		actions, err := s.Actions(ctx, pkg)
		if err != nil {
			return nil, fmt.Errorf("package '%s': %w", pkg, err)
		}
		for _, a := range actions {
			a["package"] = pkg
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *Functions) Action(ctx context.Context, ref ActionRef) (map[string]any, error) {
	d, err := s.getObj(ctx, ref.path(), "")
	if err != nil {
		return nil, err
	}
	return WithoutFunctionSecrets(d), nil
}

// Invoke 의 params 는 JSON 객체 원문이다 — 런타임 파라미터는 사용자 정의라 구조체로 받을 수 없다.
func (s *Functions) Invoke(ctx context.Context, ref ActionRef, params json.RawMessage) (map[string]any, error) {
	if params == nil {
		params = json.RawMessage("{}")
	}
	v, err := s.call(ctx, "POST", ref.path(), "timeout="+strconv.Itoa(FunctionsInvokeWaitMs), params, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("content 가 객체가 아니다: %s", truncate(AsStr(v), 200))
	}
	return m, nil
}

func (s *Functions) Triggers(ctx context.Context) ([]map[string]any, error) {
	d, err := s.getObj(ctx, "/triggers", "")
	if err != nil {
		return nil, err
	}
	return Objs(d, "triggers"), nil
}

func (s *Functions) Trigger(ctx context.Context, name string) (map[string]any, error) {
	d, err := s.getObj(ctx, "/triggers/"+encodeURIComponent(name), "")
	if err != nil {
		return nil, err
	}
	return WithoutFunctionSecrets(d), nil
}

// Activations 는 실행 이력 첫 페이지와 전체 건수다. path 가 빈 문자열이면 계정 전체다.
func (s *Functions) activations(ctx context.Context, path string) (map[string]any, error) {
	return s.getObj(ctx, path+"/activations", "pageNo=1&pageSize="+strconv.Itoa(FunctionsActivationPage))
}

func (s *Functions) Activations(ctx context.Context) (map[string]any, error) {
	return s.activations(ctx, "")
}

func (s *Functions) ActionActivations(ctx context.Context, ref ActionRef) (map[string]any, error) {
	return s.activations(ctx, ref.path())
}

func (s *Functions) TriggerActivations(ctx context.Context, trigger string) (map[string]any, error) {
	return s.activations(ctx, "/triggers/"+encodeURIComponent(trigger))
}

func (s *Functions) ActionActivation(ctx context.Context, ref ActionRef, id string) (map[string]any, error) {
	return s.getObj(ctx, ref.path()+"/activations/"+encodeURIComponent(id), "")
}

func (s *Functions) TriggerActivation(ctx context.Context, trigger, id string) (map[string]any, error) {
	return s.getObj(ctx, "/triggers/"+encodeURIComponent(trigger)+"/activations/"+encodeURIComponent(id), "")
}

// WithoutFunctionSecrets — 기본 파라미터(`parameters`)는 배포 도구가 시크릿을 주입하는 자리이고,
// `exec.code` 는 소스 원문이며, GitHub 트리거는 액세스 토큰을 평문으로 준다. 사람용 출력은
// 파라미터 키 이름만 보이므로 --json 도 이 함수를 통과한 것만 쓴다. 값은 `parameterKeys` 로
// 바꿔 무엇이 설정됐는지는 남긴다.
//
// 트리거 상세는 유형별 설정을 `execOption[].value` 에 실어 보내 비밀의 위치가 유형마다 다르고,
// 기본 파라미터가 있는 트리거는 실물을 보지 못했다. 그래서 `parameters`·`accessToken` 은 깊이와
// 무관하게, `{key: "parameters", value}` 꼴의 원소도 같은 규칙으로 가린다.
func WithoutFunctionSecrets(d map[string]any) map[string]any {
	out, _ := redactFunction(d).(map[string]any)
	if exec, ok := out["exec"].(map[string]any); ok {
		delete(exec, "code")
	}
	return out
}

func redactFunction(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			switch k {
			case "accessToken":
			case "parameters":
				out["parameterKeys"] = sortedKeys(val)
			default:
				out[k] = redactFunction(val)
			}
		}
		if Str(t, "key") == "parameters" {
			out["value"] = sortedKeys(t["value"])
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = redactFunction(val)
		}
		return out
	default:
		return v
	}
}

// sortedKeys 는 []any 로 준다 — 조회 결과 접근자(StrList 등)는 디코딩된 JSON 의 타입만 읽는다.
func sortedKeys(v any) []any {
	m, _ := v.(map[string]any)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]any, len(keys))
	for i, k := range keys {
		out[i] = k
	}
	return out
}
