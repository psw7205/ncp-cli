# 서비스 추가 레시피

NCP 공식 API 문서를 `internal/api/<name>.go` + `cmd/<name>.go` 로 옮기는 절차. 세 단계다.

```
1. 문서 확보  →  2. 매핑  →  3. 실호출 보정
```

## 1. 문서 확보 — `.md` 엔드포인트를 쓴다

`api.ncloud-docs.com` 은 모든 문서 페이지에 **LLM용 markdown 원문**을 제공한다. slug 뒤에 `.md` 를
붙이면 된다. 인증도 User-Agent 위장도 필요 없다.

```sh
curl -sS https://api.ncloud-docs.com/docs/networking-vpc-vpcmanagement-getvpclist.md
# → HTTP 200, text/markdown, 3.7KB. frontmatter(title·slug·tags·updated) + 본문 표 그대로
```

`.md` 없이 같은 URL을 curl 하면 5.5MB짜리 Document360 SPA 셸만 온다(본문은 JS 렌더링 후에만 존재).
**`.md` 를 빠뜨린 게 "문서가 안 긁힌다"의 대부분의 원인이다.**

### slug 찾기 — `llms.txt`

전체 문서 인덱스가 한 파일에 있다. 3,176개 링크, 316KB.

```sh
curl -sS https://api.ncloud-docs.com/llms.txt -o /tmp/ncp-llms.txt
grep -o 'https://[^)]*networking-vpc-[^)]*\.md' /tmp/ncp-llms.txt
```

**통째로 읽지 말고 grep 으로 좁힌다.** 316KB를 컨텍스트에 올릴 이유가 없다.

**동명 API 함정**: `getvpclist` 로 검색하면 10개가 나온다 — `analytics-vpcsearchengine-cluster-getvpclist`,
`database-vmysql-getcloudmysqltargetvpclist` … 서비스마다 같은 이름의 API가 있다.
**반드시 서비스 prefix 로 좁혀라.** 주요 prefix:

```
compute-vserver-   compute-server-   compute-cloudfunctions-
networking-vpc-    database-v{mysql,mongodb,mssql,postgresql,cache}-   ← Redis 는 vcache
management-subaccount-   management-cloudinsight-   ai-application-
common-vapidatatype-     common-apidatatype-          ← 응답 스키마 (§2)
```

slug 규칙은 `{category}-{service}-{group}-{action}` (소문자, 구분자 없음)이다. `{group}` 을 빠뜨린
`networking-vpc-getvpclist` 는 404다. **추측하지 말고 llms.txt 에서 확인한다.**

### 도메인별 차이 — `.md` 는 양쪽 다 있고, curl 이 닿는 곳만 다르다

| 도메인 | 내용 | `.md` 원문 | curl |
|---|---|---|---|
| `api.ncloud-docs.com` | API 레퍼런스 | ✅ `text/markdown` | ✅ |
| `guide.ncloud-docs.com` | 사용 가이드·콘솔 절차 | ✅ WebFetch 로만 | ❌ 403 — `.md` 를 붙여도 같다 |

가이드 도메인도 `.md` 원문을 갖고 있다. WAF 가 막는 것은 curl 이지 `.md` 가 없는 게 아니다.
**도메인이 어디든 `.md` 를 붙인다.** 빠뜨리면 렌더된 SPA 를 요약하게 되어 코드 블록과 표가 훨씬 더
뭉개진다.

### 도구 사다리

| 순서 | 도구 | 언제 |
|---|---|---|
| 1 | **`curl` + `.md`** | `api.ncloud-docs.com` — 항상 이걸 먼저 |
| 2 | **WebFetch + `.md`** | `guide.ncloud-docs.com` — WAF 가 curl 을 막는 곳 |
| 3 | agent-browser / claude-in-chrome / chrome-devtools MCP / cmux browser | 위 둘이 실패하거나, 로그인·동적 조작이 필요할 때 |

2번은 `.md` 를 붙여도 **요약 모델을 거친다.** 마크다운 원문이 입력되므로 렌더된 페이지를 넘길 때보다
낫지만, 코드 블록과 파라미터 표가 축자로 보존된다는 보장은 없다. curl 이 닿는 곳은 1번이 항상 낫다.

## 2. 읽어야 할 페이지 수는 서비스마다 다르다

먼저 API 스펙 페이지의 §응답 바디를 본다. 두 가지 스타일이 있다.

| 스타일 | 응답 바디 | 응답 예시 | 확인된 서비스 |
|---|---|---|---|
| **인라인** | 페이지 안에 필드 표 (`content.name` dot 표기) | JSON | Cloud Functions, Secret Manager |
| **참조** | 데이터타입 페이지로 링크만 | 서비스마다 다르다 — VPC 는 XML, Server 는 JSON, PostgreSQL 은 둘 다 | VPC, Server, Cloud DB for PostgreSQL |

인라인이면 그 페이지 하나로 끝난다. **참조 스타일이면 링크를 따라가야 한다.**

```
networking-vpc-vpcmanagement-getvpclist.md
   "응답 바디는 [VpcList](/docs/common-vapidatatype-vpclist)를 참조"
        └→ common-vapidatatype-vpclist.md    totalRows: Integer, vpcList: List<Vpc>
                └→ common-vapidatatype-vpc.md     실제 필드 (vpcNo, vpcName, vpcStatus …)
```

**이 경우 2~3개 페이지를 따라가야 응답 스키마가 완성된다.** API 페이지만 읽고 코드를 쓰면 필드 이름을
지어내게 된다. 데이터타입 페이지는 전부 `common-vapidatatype-` 또는 `common-apidatatype-` prefix 라
llms.txt 에서 바로 찾을 수 있다.

**함정 — 본문 링크의 대소문자를 믿지 말 것.** 문서 본문은 `List<[Vpc](/docs/common-vapidatatype-Vpc)>`
처럼 **대문자**로 링크하는데 실제 slug 는 소문자다.

```
common-vapidatatype-Vpc.md  → HTTP 404 (9 bytes)
common-vapidatatype-vpc.md  → HTTP 200, 4.5KB
```

링크를 그대로 복사해 붙이면 404 를 맞는다. **소문자로 바꾸거나 llms.txt 에서 확인한다.**
404 응답은 9 bytes 라 크기만 봐도 즉시 구분된다.

## 3. 매핑 — 어디서 뽑아 어디에 넣나

| # | 문서에서 | 코드에서 |
|---|---|---|
| 1 | base URL (요청 예시의 curl 에 있다) | `internal/api/site.go` 의 `apigwHosts` 필드와 **모든 사이트** profile 의 값. 생성자는 `c.site.apigw.<name>` 을 읽는다 |
| 2 | 메서드 + URI 표 (`GET \| POST` / `/vpc/v2/getVpcList`) | `s.c.Request(ctx, s.host, "GET", pathWithQuery, nil)` |
| 3 | 요청 쿼리 파라미터 표 | 쿼리스트링 문자열 조립 + 커맨드 인자 |
| 4 | 요청 바디 표 | 요청 바디 **구조체** (필드 순서가 보존된다) |
| 5 | 응답 필드 표 (인라인 또는 데이터타입 페이지 — §2) | `map[string]any` 언랩 + `cmd/<name>.go` 의 렌더러 |
| 6 | 응답 예시의 최상위 태그 | `{action}Response` 래퍼 이름 |
| 7 | 페이지 제목·설명 한 줄 | `service("<name>", "<한 줄 설명>", ...)` |

조회 응답은 `map[string]any` 로 다룬다. 구조체로 받으면 정의하지 않은 필드가 조용히 사라지는데,
`--json` 이 응답 원문을 그대로 흘리는 것이 계약이다. 경로 접근자는 `internal/api/json.go` 에 있다
(`api.Str(d, "cachingConfig", "edgeAuth", "tokenName")`).

변이 `--json` 페이로드는 반대로 **구조체**다. 정의한 필드 외에는 새어나갈 수 없어 비밀 억제가
타입으로 강제된다.

## 4. NCP 공통 API 문법

`ncloud.apigw.ntruss.com` 계열 전반에 적용된다. 서비스마다 재발견하지 말 것.

**`responseFormatType=json` 은 실질 필수다.** 문서상 Optional 이지만 `xml` 이 기본값이다.
빠뜨리면 XML 이 와서 JSON 디코딩이 실패하고 `Response.JSON` 이 `nil` 이 된다.

**배열 파라미터는 `.N` 인덱스로 편다.** 1부터 시작. 표준 `?a[]=` 나 반복 키가 아니다.

```
vpcNoList.1=1234&vpcNoList.2=2345
serverInstanceNoList.1=11111111&serverInstanceNoList.2=22222222
```

문서에 `vpcNoList.N` 처럼 `.N` 이 붙은 타입 `List[String]` 이 그것이다.

**응답은 `{action}Response` 로 한 겹 감싸이고, 공통 필드가 따라온다.**

```
getVpcListResponse = { requestId, returnCode, returnMessage, totalRows, vpcList }
getSubnetListResponse = { …, subnetList }
```

**코드성 필드는 `{code, codeName}` 중첩 객체다.** `vpcStatus`, `subnetType`, `usageType` 등.
평평한 문자열이 아니라 `vpcStatus.code` 로 꺼내야 한다.

**조회 API도 POST 를 받지만 파라미터는 쿼리스트링이다.** body 가 아니다. 서명 대상도 쿼리를 포함한
경로이므로 GET 과 다룰 게 없다.

**HTTP 200 본문에 `error` 가 실려 온다.** 상태코드만 믿으면 실패를 빈 목록으로 오독한다.
`internal/api/errors.go` 의 `checkEnvelope()` 가 apigw 공통 부분을 담당하므로 새 서비스는
그것을 부르고, 서비스 고유 봉투(`code`, `success` 등)만 이어서 검사한다.

서비스 고유 실패가 **4xx 로** 오면 `checkEnvelope()` 를 쓰지 않는다. 그 함수는 HTTP 실패를 먼저
확정해 고유 본문을 `HTTP 400 — <원문>` 으로 뭉갠다. 그 두 단계인 `gatewayError()` 와 `httpFailure()`
를 따로 부르고 고유 검사를 사이에 끼운다 — Billing·Cloud Insight·Cloud Log Analytics 가 그렇다.

**페이지네이션은 서비스마다 다르다.** VPC 계열엔 없다. `totalRows` 가 응답에 있다고 페이징이 있는 건
아니다. 문서에서 확인하기 전에 `pageNo`/`pageSize` 를 가정하지 말 것.

## 5. 실호출 보정 — 건너뛰지 말 것

참조 스타일 서비스(§2) 중 VPC 처럼 **응답 예시가 XML 뿐인 곳이 있다.** 우리는 `responseFormatType=json`
으로 호출하므로 그 예시를 그대로 쓸 수 없다. XML 태그 이름이 JSON 키와 1:1로 대응한다는 것은
VPC 서비스 모듈을 실호출로 검증하며 확인한 사실이지, 문서가 보장하는 게 아니다.

매핑 직후 반드시 한 번 실호출해서 원본 JSON 을 눈으로 본다.

```sh
go build -o ncp . && ./ncp <service> <command>
```

추측으로 경로를 늘리지 말고, 실물을 보고 언랩 경로를 확정한다.

**URI 자체가 틀린 문서가 있다.** Global Edge 의 엣지 상세 조회는 문서가 `/api/v1/cdn-edge/{edgeId}`
단수형으로 적어 두었고 요청 형식 표와 curl 예시가 **둘 다** 단수형이라 오타로 보이지 않는다.
실제로 부르면 404 이고, 복수형 `/api/v1/cdn-edges/{edgeId}` 가 200 이다. 같은 서비스의 다른 8개
엔드포인트도 단수·복수가 섞여 있어 규칙으로 유추할 수도 없다.

**표와 예시가 일치한다는 것은 검증이 아니다.** 같은 원본에서 생성된 두 표현일 뿐이다.
문서를 아무리 꼼꼼히 읽어도 이 부류는 걸러지지 않으니, 조회 계열 하나는 반드시 실제로 쳐 본다.

**요청 예시가 파라미터 표와 모순될 수 있다.** Secret Manager `getSecretList` 는 표에
`pageNo` 기본값 1 이라 적어두고 curl 예시는 `?pageNo=0` 을 쓴다. 실제로 `0` 은
`400 INVALID_FIELD_VALUE` 다. **예시보다 표를 믿고, 경계값은 실호출로 확인한다.**

**빈 결과를 성공으로 읽지 말 것.** 엔드포인트나 스코프가 틀렸을 때 에러가 아니라 200 + 빈
목록이 오는 서비스가 있다(Secret Manager 의 KMS 격리/전역 엔드포인트). 빈 목록을 받으면
원문 JSON 의 `totalCount` 를 보고, 언랩 경로 오류인지 정말 없는 것인지 갈라야 한다.

## 6. 완료 체크리스트

- [ ] `llms.txt` 에서 **서비스 prefix 로 좁혀** 정확한 slug 확인 (동명 API 주의)
- [ ] `curl <slug>.md` 로 API 스펙 원문 확보
- [ ] §응답 바디가 인라인인지 참조인지 확인 — 참조면 **데이터타입 페이지까지** 확보 (slug 는 소문자)
- [ ] host·리전 표를 `internal/api/site.go` 의 **모든 사이트** profile 에 넣는다 — 서비스 파일에 host 상수를 두지 않는다.
  공공 host 는 gov 문서(`api-gov.ncloud-docs.com/llms.txt`)와 무인증 요청(401 이면 있음, 404 면 없음)으로 확인한다
  (`docs/auth.md` §사이트). 빈 칸은 `TestSiteProfilesComplete` 가 거부한다. 사이트에 없는 서비스는 생성자가
  `c.site.absent(...)` 로 요청 전에 거부한다(Secret Manager 참고)
- [ ] `internal/api/<name>.go` 작성 — `call()` 래퍼, 메서드
- [ ] 쿼리 값은 `encodeURIComponent()` 로 인코딩 (`url.QueryEscape` 아니다 — `docs/auth.md` §함정 5)
- [ ] `pathWithQuery` 를 문자열로만 조립 (`url.Values.Encode()` 금지 — §함정 1)
- [ ] `responseFormatType=json` 포함 (공통 API 계열)
- [ ] `checkEnvelope()` + 서비스 고유 봉투 검사, 순서는 본문 error → 고유 실패 → HTTP
  (고유 실패가 4xx 로 오면 `gatewayError()` / `httpFailure()` 사이에 끼운다)
- [ ] 요청 바디는 구조체, 조건부 필드는 `omitempty`
- [ ] `cmd/<name>.go` 작성 — `service()` + `leaf(spec{...})`, 렌더러는 `io.Writer` 를 받는다
- [ ] stdout 은 `output.Emit` 한 번으로 — 조회는 언랩된 응답, 변이는 식별 필드 구조체
- [ ] 사람 출력이 감춘 값(키·토큰·값 echo)이 `--json` 페이로드에 없는지 확인
- [ ] `cmd/root.go` 의 `AddCommand` 에 등록 (**등록 순서가 usage 트리 순서다**)
- [ ] `docs/auth.md` §서비스별 host 표·§응답 봉투 표·§페이지네이션 표(페이징이 있으면)에 추가
- [ ] `internal/api/<name>_test.go` — 요청 형태·언랩·에러 봉투를 `newHarness` 로 고정
- [ ] `internal/api/site_test.go` 의 `TestSiteRequestURLs` 에 사이트별 행 추가 — harness 는 host 를 덮으므로 실제 host 는 여기서만 검증된다
- [ ] `cmd/render_test.go` — 사람용 출력 줄을 fixture 로 고정
- [ ] `go test ./... && go vet ./... && gofmt -l .`
- [ ] **실호출 1회** — JSON 실물 확인 후 언랩 경로 확정
- [ ] `./ncp --json <service> <command>` 로 페이로드가 유효한 JSON 인지 확인
- [ ] `./ncp` usage 에 새 커맨드가 뜨는지 확인
