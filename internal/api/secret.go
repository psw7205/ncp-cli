// Secret Manager — signature v2 계열이지만 REST 스타일이라 VPC 계열과 언랩 경로가 다르다.
// 응답 봉투가 `{ code, data }` 이고 `responseFormatType` 도 `.N` 배열 문법도 쓰지 않는다.
//
// 공식 스펙: https://api.ncloud-docs.com/docs/secretmanager-api-overview
// 설계 근거·함정: docs/superpowers/specs/2026-07-30-secret-manager-design.md

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const secretTimeout = 20 * time.Second

// SplitEndpoint 는 엔드포인트를 origin 과 basePath 로 쪼갠다.
//
// 격리 키와 일본 리전 엔드포인트는 `ocapi-*.ncloud.com/secretmanager` 처럼 **host 에 path 가
// 붙는다.** 그 문자열을 Request 의 host 로 그대로 넘기면 요청 URL 에는 `/secretmanager` 가
// 들어가지만 서명 입력에는 빠진다 — docs/auth.md §함정 4 가 경고하는 갈라짐 그 자체다.
//
// basePath 를 pathWithQuery **앞에** 붙이면 URL 과 서명 입력이 여전히 같은 문자열 하나에서
// 나온다. ocapi 게이트웨이가 prefix 를 포함해 서명을 검증한다는 것은 실호출로 확인한 사실이다.
func SplitEndpoint(endpoint string) (origin, basePath string, err error) {
	u, perr := url.Parse(endpoint)
	// url.Parse 는 스킴 없는 문자열을 relative URL 로 읽고 에러를 내지 않는다. Scheme·Host 를
	// 직접 봐야 그 오설정을 거부할 수 있다.
	if perr != nil || u.Scheme == "" || u.Host == "" {
		return "", "", fmt.Errorf(
			"NCP_SECRETMANAGER_ENDPOINT 가 URL 이 아니다: '%s' — https:// 를 포함한 전체 URL 로 설정 (.env.example 참조)",
			endpoint)
	}
	// 뒤 슬래시가 남으면 `//api/v1/...` 이 되어 서명까지 오염된다.
	return u.Scheme + "://" + u.Host, strings.TrimRight(u.Path, "/"), nil
}

type Secret struct {
	c    *Client
	host string
	base string
}

// NewSecret 의 override 는 NCP_SECRETMANAGER_ENDPOINT 다. "" 이면 사이트의 기본 엔드포인트를 쓴다.
// 사이트에 Secret Manager 가 없으면 override 를 보기 전에 거부한다 — override 를 받아 주면 이
// 사이트의 키가 다른 사이트의 엔드포인트로 나간다.
//
// 엔드포인트가 틀렸을 때의 증상은 에러가 아니라 **빈 목록**이다. KMS 격리 키 엔드포인트와 전역
// 엔드포인트가 둘 다 200 을 주기 때문에 조용히 "시크릿 없음" 이 되므로, 목록이 비면 여기를 먼저
// 의심한다.
func NewSecret(c *Client, override string) (*Secret, error) {
	endpoint := c.site.secretManager
	if endpoint == "" {
		return nil, c.site.absent("Secret Manager")
	}
	if override != "" {
		endpoint = override
	}
	origin, base, err := SplitEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &Secret{c: c, host: origin, base: base}, nil
}

func (s *Secret) call(ctx context.Context, method, path string, body any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()

	r, err := s.c.Request(ctx, s.host, method, s.base+path, body)
	if err != nil {
		return nil, err
	}
	if err := checkEnvelope(r); err != nil {
		return nil, err
	}
	m, ok := r.JSON.(map[string]any)
	if !ok {
		return nil, &HTTPError{Status: r.Status, Text: r.Text}
	}
	// data 는 성공 응답의 페이로드. null 을 주는 API 도 있어 빈 객체로 접는다.
	if d := Obj(m, "data"); d != nil {
		return d, nil
	}
	return map[string]any{}, nil
}

// secretId 는 64자 hex 다. 시크릿 이름은 3~15자에 영문자로 시작해야 하므로 둘은 절대 겹치지
// 않는다 — 덕분에 `--by-id` 류의 플래그 없이 인자 하나로 이름/ID 를 모두 받을 수 있다.
var secretIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{64}$`)

func LooksLikeSecretID(s string) bool { return secretIDPattern.MatchString(s) }

// 문서 제약: 3~15자, 영문자·숫자·'-'·'_', 시작은 영문자. API 왕복 전에 로컬에서 걸러낸다.
var secretNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{2,14}$`)

func AssertSecretName(name string) error {
	if secretNamePattern.MatchString(name) {
		return nil
	}
	return fmt.Errorf("invalid secret name '%s' — 영문자로 시작하는 3~15자, 영문자·숫자·'-'·'_' 만 허용", name)
}

// Create Secret 은 JSON 객체가 아닌 값을 json형식 에러로 거부한다(실호출 확인 — set 경로는
// 미검증이라 create 에만 건다). 왕복 전에 감싸는 법을 안내한다.
func AssertSecretValue(value string) error {
	if _, ok := jsonObjectKeys(value); ok {
		return nil
	}
	return errors.New(`invalid secret value — JSON 객체만 허용된다. 평문 값은 '{"KEY":"<값>"}' 로 감싼다`)
}

// InferRotationTargets — secretValue.rotationTargets 는 Required 이며 "값 JSON 안에서 교체
// 대상이 될 키" 목록이다. 값이 JSON 객체면 최상위 키 전체를, 아니면 빈 배열을 보낸다.
func InferRotationTargets(value string) []string {
	if keys, ok := jsonObjectKeys(value); ok {
		return keys
	}
	return []string{}
}

// jsonObjectKeys 는 값이 JSON 객체일 때 최상위 키를 **등장 순서대로** 준다.
// map 으로 받으면 순서가 사라지는데, 이 목록은 요청 바디에 그대로 실린다.
func jsonObjectKeys(value string) ([]string, bool) {
	dec := json.NewDecoder(strings.NewReader(value))
	dec.UseNumber()

	t, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return nil, false
	}

	keys := []string{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, false
		}
		k, ok := kt.(string)
		if !ok {
			return nil, false
		}
		keys = append(keys, k)
		// 값은 통째로 건너뛴다 — 중첩 구조도 Decode 한 번으로 소비된다.
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, false
		}
	}
	if _, err := dec.Token(); err != nil { // 닫는 '}'
		return nil, false
	}
	// '{"a":1}x' 를 객체로 읽지 않는다 — JSON.parse 도 거부한다.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return keys, true
}

// List 는 목록 전체를 모은다. pageNo / totalPageNo 페이지네이션이 있고 **1-base** 다 —
// Sub Account 의 page 는 0-base 라 복사해 오면 첫 페이지를 두 번 읽는다.
func (s *Secret) List(ctx context.Context) ([]map[string]any, error) {
	out := []map[string]any{}
	for page := 1; ; page++ {
		d, err := s.call(ctx, "GET", "/api/v1/secrets?pageNo="+strconv.Itoa(page), nil)
		if err != nil {
			return nil, err
		}
		batch := Objs(d, "secretList")
		out = append(out, batch...)

		total := 1
		if n, err := strconv.Atoi(Str(d, "totalPageNo")); err == nil {
			total = n
		}
		// batch 가 비면 멈춘다 — totalPageNo 를 믿고 도는 루프의 안전벨트.
		if len(batch) == 0 || page >= total {
			return out, nil
		}
	}
}

// ResolveID — 이 모듈의 존재 이유. API 에는 이름으로 조회하는 엔드포인트가 없어서 목록을 훑는다.
func (s *Secret) ResolveID(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", errors.New("secret name 또는 secretId 가 필요하다")
	}
	if LooksLikeSecretID(ref) {
		return ref, nil
	}
	list, err := s.List(ctx)
	if err != nil {
		return "", err
	}
	m, err := PickOne(ref, list, RefSpec{
		Kind: "secret", Hint: "'ncp secret list' 로 확인",
		NameKey: "secretName", IDKey: "secretId", IDLabel: "secretId",
		Detail: func(m map[string]any) string { return "(" + Str(m, "secretStatus") + ")" },
	})
	if err != nil {
		return "", err
	}
	return Str(m, "secretId"), nil
}

func (s *Secret) path(id, suffix string) string {
	return "/api/v1/secrets/" + encodeURIComponent(id) + suffix
}

func (s *Secret) Get(ctx context.Context, id string) (map[string]any, error) {
	return s.call(ctx, "GET", s.path(id, ""), nil)
}

func (s *Secret) Values(ctx context.Context, id string) (map[string]any, error) {
	return s.call(ctx, "GET", s.path(id, "/values"), nil)
}

// SetActive 는 ACTIVE 스테이지만 바꾼다.
//
// 전체 스테이지 API(`PUT /values`)는 바디에 없는 스테이지를 **삭제한다.** previous 는 롤백
// 자산이고 pending 은 진행 중인 교체 작업의 상태라, 교체 중에 부르면 교체를 깨뜨린다.
func (s *Secret) SetActive(ctx context.Context, id, value string) error {
	// 응답은 암호화된 값(ncpkms:v1:…)을 되돌려준다 — 호출자에게 넘기지 않는다.
	_, err := s.call(ctx, "PUT", s.path(id, "/values/active"), secretValueBody{Value: value})
	return err
}

func (s *Secret) SetMemo(ctx context.Context, id, memo string) (string, error) {
	d, err := s.call(ctx, "PUT", s.path(id, "/memo"), secretMemoBody{Memo: memo})
	if err != nil {
		return "", err
	}
	return Str(d, "memo"), nil
}

func (s *Secret) Create(ctx context.Context, name, value, memo string) (map[string]any, error) {
	// autoRotationYN=N / protectionKeyType=DEFAULT 조합에서 autoRotationPeriod·triggerId·
	// kmsKeyTag 가 조건부 필수에서 빠진다. 자동 교체와 사용자 관리 키는 트리거(Cloud
	// Functions)와 KMS 키를 먼저 준비해야 하는 별개 작업이라 여기 범위가 아니다.
	//
	// kmsBoundaryType 은 격리 키 엔드포인트에서 MISSING_REQUIRED_FIELD 로 거부되는 것을
	// 실호출로 확인했다(2026-08-19). 신규 시크릿은 전역 키를 선택할 수 없어 create 는
	// 사실상 격리 엔드포인트 전용이므로 ISOLATED 고정이 안전하다.
	return s.call(ctx, "POST", "/api/v1/secrets", secretCreateBody{
		SecretName:        name,
		SecretType:        "BASIC",
		AutoRotationYN:    "N",
		ProtectionKeyType: "DEFAULT",
		KMSBoundaryType:   "ISOLATED",
		SecretValue:       secretCreateValue{Value: value, RotationTargets: InferRotationTargets(value)},
		Memo:              memo,
	})
}

// Transition — enable / disable / request-deletion / cancel-deletion 은 전부 "POST 한 방 →
// secretStatus 전이" 형태다.
func (s *Secret) Transition(ctx context.Context, id, action string) (map[string]any, error) {
	return s.call(ctx, "POST", s.path(id, "/"+action), nil)
}

const secretLogPageSize = 100

// Logs 는 기간 안의 이용 로그를 모은다. 문서상 페이지 필드 이름이 목록 API 와 다르다 —
// `secretList`/`totalPageNo` 가 아니라 `result`/`totalPage` 다(실물 미확인 — 짧은 페이지로도
// 멈춘다). 시각은 ms 다.
func (s *Secret) Logs(ctx context.Context, id string, from, to time.Time) ([]map[string]any, error) {
	out := []map[string]any{}
	for page := 1; ; page++ {
		d, err := s.call(ctx, "GET", s.path(id, "/logs")+
			"?pageNo="+strconv.Itoa(page)+"&pageSize="+strconv.Itoa(secretLogPageSize)+
			"&timestampFrom="+strconv.FormatInt(from.UnixMilli(), 10)+
			"&timestampTo="+strconv.FormatInt(to.UnixMilli(), 10), nil)
		if err != nil {
			return nil, err
		}
		batch := Objs(d, "result")
		for _, l := range batch {
			// message 는 data 를 JSON 문자열로 한 번 더 담고 교체 작업의 jobToken 을 싣는다(문서 응답 예시).
			delete(l, "message")
		}
		out = append(out, batch...)

		if len(batch) < secretLogPageSize {
			return out, nil
		}
		if total, err := strconv.Atoi(Str(d, "totalPage")); err == nil && page >= total {
			return out, nil
		}
	}
}

func (s *Secret) Triggers(ctx context.Context) ([]map[string]any, error) {
	d, err := s.call(ctx, "GET", "/api/v1/triggers", nil)
	if err != nil {
		return nil, err
	}
	return Objs(d, "triggerList"), nil
}

func (s *Secret) ProtectionKeys(ctx context.Context) ([]map[string]any, error) {
	d, err := s.call(ctx, "GET", "/api/v1/keys", nil)
	if err != nil {
		return nil, err
	}
	return Objs(d, "keyList"), nil
}

// ResolveTriggerID 는 트리거 아이디나 이름을 아이디로 바꾼다. 둘의 형식이 문서에 없어 목록에서
// 아이디가 먼저 맞는지 보고, 아니면 이름으로 찾는다.
func (s *Secret) ResolveTriggerID(ctx context.Context, ref string) (string, error) {
	triggers, err := s.Triggers(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range triggers {
		if Str(t, "id") == ref {
			return ref, nil
		}
	}
	m, err := PickOne(ref, triggers, RefSpec{
		Kind: "trigger", Hint: "'ncp secret triggers' 로 확인",
		NameKey: "name", IDKey: "id", IDLabel: "트리거 아이디",
		Detail: func(m map[string]any) string { return "(" + Str(m, "platform") + " " + Str(m, "region") + ")" },
	})
	if err != nil {
		return "", err
	}
	return Str(m, "id"), nil
}

// AssertRotationPeriod — 문서 범위 1~730일. 0 은 "생략" 이라 호출자가 거르기 전에 오지 않는다.
func AssertRotationPeriod(days int) error {
	if days >= 1 && days <= 730 {
		return nil
	}
	return fmt.Errorf("교체 주기는 1~730일이어야 한다: %d", days)
}

// EnableAutoRotation — 트리거가 연결돼 있지 않으면 triggerId 가 조건부 필수다. 그 판정은
// 상세 조회가 필요해 호출자가 한다. 빈 값은 필드를 생략해 서버 기본값(90일·기존 트리거)을 쓴다.
func (s *Secret) EnableAutoRotation(ctx context.Context, id string, days int, triggerID string) (map[string]any, error) {
	return s.call(ctx, "POST", s.path(id, "/enable-auto-rotation"),
		secretRotationBody{RotationPeriod: days, TriggerID: triggerID})
}

func (s *Secret) DisableAutoRotation(ctx context.Context, id string) (map[string]any, error) {
	return s.call(ctx, "POST", s.path(id, "/disable-auto-rotation"), nil)
}

// CancelRotation — slug 는 cancel-rotation-job 이지만 URI 에는 job 이 없다.
func (s *Secret) CancelRotation(ctx context.Context, id string) error {
	_, err := s.call(ctx, "POST", s.path(id, "/cancel-rotation"), nil)
	return err
}

type secretRotationBody struct {
	RotationPeriod int    `json:"rotationPeriod,omitempty"`
	TriggerID      string `json:"triggerId,omitempty"`
}

type secretValueBody struct {
	Value string `json:"value"`
}

type secretMemoBody struct {
	Memo string `json:"memo"`
}

type secretCreateBody struct {
	SecretName        string            `json:"secretName"`
	SecretType        string            `json:"secretType"`
	AutoRotationYN    string            `json:"autoRotationYN"`
	ProtectionKeyType string            `json:"protectionKeyType"`
	KMSBoundaryType   string            `json:"kmsBoundaryType"`
	SecretValue       secretCreateValue `json:"secretValue"`
	Memo              string            `json:"memo,omitempty"`
}

type secretCreateValue struct {
	Value           string   `json:"value"`
	RotationTargets []string `json:"rotationTargets"`
}
