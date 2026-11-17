# NCP API 인증

NCP API는 인증 체계가 **두 갈래**다. 어느 쪽인지부터 판별해야 한다.

| 체계 | 대상 | 서명 | 이 repo에서 |
|---|---|---|---|
| **signature v2** | `*.apigw.ntruss.com` 계열 전부 | HmacSHA256 + 커스텀 헤더 3종 | `internal/api/sign.go` · `client.go` 가 담당 |
| **AWS SigV4** | Object Storage (S3 호환) | AWS SDK 가 처리 | 범위 밖 — 아래 §S3 참조 |

## signature v2

### 요청 헤더

| 헤더 | 필수 | 설명 |
|---|---|---|
| `x-ncp-apigw-timestamp` | O | Unix epoch 기준 **밀리초**. API Gateway 서버와 5분 이상 벌어지면 무효 |
| `x-ncp-iam-access-key` | O | 발급받은 Access Key (서브 계정 키 권장) |
| `x-ncp-apigw-signature-v2` | O | 아래 서명 문자열의 HmacSHA256 → Base64 |
| `Content-type` | 상황 | JSON 요청 시 `application/json` |

`http.Header.Set` 은 헤더 이름을 canonical form 으로 바꾼다. `client.go` 는 맵에 직접 넣어
소문자 이름을 그대로 보낸다 — 게이트웨이가 대소문자를 어떻게 다루는지 추측하지 않기 위해서다.

### 서명 문자열

```text
{METHOD} {path+query}\n{timestamp}\n{accessKey}
```

Secret Key를 HMAC 키로 SHA-256 해시 후 Base64 인코딩한다.

### 함정 1–3

1. **`path+query`는 실제 요청 URL과 바이트 단위로 일치해야 한다 — 쿼리 파라미터 순서 포함.**
   `?regionCode=KR&responseFormatType=json` 과 `?responseFormatType=json&regionCode=KR` 은
   같은 요청이지만 서명이 완전히 다르고, 서버는 후자를 401로 거부한다.
   `internal/api/sign_test.go` 가 이 성질을 골든 벡터로 고정해 둔다.
   → `Client.Request()` 가 `pathWithQuery` 를 **하나만** 받는 이유. URL 조립과 서명 입력을
   따로 만드는 코드를 작성할 수 없게 막는 설계다.

   **Go 에서는 더 위험하다.** `url.URL.Query()` / `url.Values.Encode()` 는 키를 알파벳
   정렬하고 값을 재인코딩한다. 서명 경로에 한 번 끼우면 전량 401이 되고, 증상이 자격증명
   오류와 구분되지 않는다. path+query 는 문자열로만 다룬다.
2. **timestamp는 초가 아니라 밀리초다.** 초를 넣으면 5분 skew 검사에 걸려 인증 실패한다.
3. **host는 서비스마다 다르지만 서명 규약은 같다.** 새 서비스를 붙일 때 서명 코드를 다시 짜지 말 것.

### 함정 4 — 엔드포인트에 path 가 붙는 경우

`ocapi-*.ncloud.com/secretmanager` 처럼 문서가 주는 "API URL" 에 path 가 포함된 서비스가 있다.
이 문자열을 `Client.Request()` 의 `host` 로 그대로 넘기면 요청 URL 에는 `/secretmanager` 가
들어가지만 **서명 입력에는 빠진다.** §함정 1 과 같은 갈라짐이고, 증상도 같은 401 이다.

`host` 는 origin 만 받고, path prefix 는 `pathWithQuery` **앞에** 붙여야 한다. 그래야 서명 입력과
요청 URL 이 계속 같은 문자열 하나에서 나온다. 구현은 `internal/api/secret.go` 의
`SplitEndpoint()` 이고, `sign_test.go` 가 prefix 포함 서명을 골든 벡터로 고정한다.

`ocapi` 게이트웨이가 prefix 를 **포함해** 서명을 검증한다는 것은 실호출로 확인한 사실이다
(`/secretmanager/api/v1/secrets?pageNo=1` 로 서명 → 200).

**Go 고유 함정**: `url.Parse("ocapi-kr.ncloud.com/secretmanager")` 는 **에러를 내지 않는다.**
스킴 없는 문자열을 relative URL 로 읽어 `Scheme` 이 빈 문자열이 된다. `Scheme` 과 `Host` 를
직접 검사해야 이 오설정이 조용히 통과하지 않는다.

### 함정 5 — 쿼리 값 인코딩

`url.QueryEscape` 는 공백을 `+` 로 바꾸고 `!~*'()` 를 퍼센트 인코딩한다. `url.PathEscape` 는
`&` 와 `=` 를 그대로 둔다. 어느 쪽도 JS `encodeURIComponent` 와 같지 않다. 서명 입력이 곧
URL 이라 근사치를 쓰면 조용한 401 이 되므로, `internal/api/sign.go` 가 직접 구현한다.

### 서비스별 host

| 서비스 | host | 비고 |
|---|---|---|
| 공통 API (VPC, Server, ACG 등) | `https://ncloud.apigw.ntruss.com` | 서비스 전용 host 없음 |
| Cloud DB for PostgreSQL | `https://ncloud.apigw.ntruss.com` | 공통 API host 에 `/vpostgresql/v2/` prefix. 목록 API 원소는 엔진 버전·도메인·백업 설정이 빠진 요약이라 상세 조회를 따로 부른다. 사용자 추가·변경은 비밀번호를 쿼리스트링으로 보낸다 — 전송 에러(`*url.Error`)가 URL 을 실으므로 에러에서 지운다 |
| Cloud Functions | `https://cloudfunctions.apigw.ntruss.com` | 싱가포르 `sg-`, 일본 `jp-` prefix |
| SENS (SMS/Push) | `https://sens.apigw.ntruss.com` | |
| Geolocation | `https://geolocation.apigw.ntruss.com` | |
| Cloud Outbound Mailer | `https://mail.apigw.ntruss.com` | |
| Global Edge (CDN) | `https://edge.apigw.ntruss.com` | 응답 봉투가 `{ code, message, result }` — 성공은 `code: '0000'` |
| Sub Account | `https://subaccount.apigw.ntruss.com` | 응답이 래퍼 없는 REST — 실패는 `{ errorCode, message }`, 변이는 `{ success, ... }`. External Access 는 별도 host (`externalaccess.apigw.ntruss.com`) |
| NKS (Kubernetes Service) | `https://nks.apigw.ntruss.com` | 리전이 host 가 아니라 **URI path 에 박힌다** — KR `/vnks/v2`, 싱가포르 `/vnks/sgn-v2`, 일본 `/vnks/jpn-v2`. 응답은 래퍼 없는 REST |
| Billing (Cost and Usage) | `https://billingapi.apigw.ntruss.com` | base path `/billing/v1` 은 pathWithQuery 에 붙인다. 청구 월·사용일은 KST 기준 |
| Cloud Insight | `https://cw.apigw.ntruss.com` | base path `/cw_fea/real/cw/api`. 틀린 metric·dimension·보관 기간 밖 조회가 에러가 아니라 200 + `[]` 다. Event Rule·감시 대상 그룹 목록은 없는 `prodKey` 도, 이벤트 상세는 없는 id 도 200 + 빈 목록이다. 유지 보수 일정은 시각이 **ms** 이고(초는 에러 없이 0건) 구간 31일 이상은 400 이다 |
| Cloud Log Analytics | `https://cloudloganalytics.apigw.ntruss.com` | 리전이 URI 에 박힌다 — `/api/{kr,sgn,jpn,uswn,den}-v1`. 시각은 **ms** 다 — 초로 보내면 에러 없이 0건이다. 서비스를 쓰지 않는 리전은 봉투 없이 201 + 빈 본문이다. 수집 대상 서버 목록의 `collectingInfo.configKey` 는 에이전트 Install Key 라 `--json` 에서 뺀다 |
| Secret Manager (KR · KMS 격리 키) | `https://ocapi-kr.ncloud.com/secretmanager` | 기본값. **host 에 path 가 붙는다** — §함정 4 |
| Secret Manager (KR · KMS 전역 키) | `https://secretmanager.apigw.ntruss.com` | 레거시. 신규 시크릿은 전역 키를 선택할 수 없다 |
| Secret Manager (JPN) | `https://ocapi-jp.ncloud.com/secretmanager` | 격리 키만 지원 |

리전 prefix 유무는 서비스마다 다르므로 각 서비스 공식 문서로 확인한다.

Secret Manager 는 **엔드포인트가 틀려도 401 이 아니라 200 + 빈 목록**을 준다. 격리 키 시크릿을
전역 키 엔드포인트로 조회하면 `totalCount: 0` 이 온다. 목록이 비면 자격증명을 의심하기 전에
`NCP_SECRETMANAGER_ENDPOINT` 를 확인한다.

## 응답 봉투 — 서비스 계열마다 다르다

`internal/api/errors.go` 의 `checkEnvelope()` 가 apigw **공통** 실패만 판정한다. 서비스별 봉투는
각 서비스 파일이 이어서 본다. 이 경계를 지키지 않으면 같은 문장이 서비스마다 복사되고 드리프트한다.

| 서비스 | 성공 봉투 | 추가 실패 검사 |
|---|---|---|
| VPC · Server (ACG · NIC 포함) · Cloud DB for PostgreSQL | `{action}Response.{resource}List` | 400 + `{ responseError: { returnCode, returnMessage } }` (**HTTP 검사보다 먼저**) |
| Secret Manager | `{ code, data }` → `data ?? {}` | 없음 |
| Global Edge | `{ code, message, result }` | `code != "0000"` (없는 인증서 슬롯은 403 으로 온다 — **HTTP 검사보다 먼저**) |
| Sub Account | 래퍼 없음. 목록 `{ page, items, isLast }`, 키 조회는 배열. 정책·그룹 연결 변이는 대상별 `[{ success, id, name }]` 배열. 정책 삭제는 빈 본문 200 | `errorCode` 존재(**HTTP 검사보다 먼저**), `success == false`(배열이면 원소마다) — 정책 유효성 확인만 예외로, `success: false` 가 확인 결과다 |
| NKS | 리소스 키 하나짜리 객체. addon 상세·IP ACL·OIDC 는 래퍼 없는 객체, 버전·서버 이미지·서버 스펙 조회는 맨몸 배열. 없는 access entry 는 404 가 아니라 200 + `{"accessEntry":{}}` | 없음 |
| Billing | `{action}Response.{resource}List` (VPC 와 같다) | 400 + `{ responseError: { returnCode, returnMessage } }` (**HTTP 검사보다 먼저**) |
| Cloud Insight | 래퍼 없음. 배열 또는 객체 | 4xx + `{ code, msg }` (**HTTP 검사보다 먼저**) |
| Cloud Log Analytics | `{ code, message, result }` — 성공은 `code: 0` | `code != 0` (400 으로도 온다 — **HTTP 검사보다 먼저**) |

**검사 순서가 계약이다.** NCP 는 200 본문에도 `error` 를 실어 보내고, 4xx 일 때도 본문 `error` 가
원문 text 보다 구체적이다. HTTP 상태를 먼저 보면 4xx + error 케이스가 `HTTP 401 — <원문>` 으로
뭉개진다.

## 페이지네이션 — 서비스마다 반대다

| 서비스 | 첫 페이지 | 종료 판정 |
|---|---|---|
| Secret Manager | `pageNo=1` | `pageNo >= totalPageNo` |
| Secret Manager 로그 | `pageNo=1` (`pageSize=100`). 문서상 필드가 목록과 다르다 — `result` / `totalPage` (실물 미확인) | 짧은 페이지 또는 `pageNo >= totalPage` |
| Global Edge 인증서 · 인증서의 연결 엣지 | `pageNo=1` (`offset=50`). `pageNo=0` 도 첫 페이지고, 50 을 넘는 `offset` 은 에러 없이 50 으로 깎인다 | 빈 페이지 또는 누적 `>= pageable.totalCount` |
| Sub Account | `page=0` (`size=100`) | `isLast != false` |
| Billing | `pageNo=1` (`pageSize=1000`, 0 은 906) | 빈 페이지 또는 누적 `>= totalRows` |
| Cloud Insight 이벤트 | 바디 `pageNum=1` (`pageSize=100`) | 빈 페이지 또는 누적 `>= totalRecords` |
| Cloud Log Analytics 검색 | 바디 `pageNo=1` (`pageSize` 1~100, 총 1만 건 상한) | `isPaged == false` 또는 빈 페이지 |
| Cloud Log Analytics 수집 대상·내보내기 목록 | `pageNo=1` (`pageSize=100`) | 빈 페이지 또는 누적 `>= totalCount`. 여기서 `isPaged` 는 다음 페이지 유무가 아니다 — 한 페이지짜리·0건 목록도 `true` 다. 빈 목록은 `null` 이다 |
| Cloud Insight Event Rule 목록 | 바디 `pageNum=1` (`pageSize=100`) | 빈 페이지 또는 `pageNum >= totalPages` |
| Cloud Insight 유지 보수 일정 | `pageNum=1` (`pageSize=100`) | 빈 페이지 또는 `pageNum >= pageNumTotal` |
| NKS addon 목록 | `page=1` (`size=50`). `page=0` 은 에러 없이 1 로 바뀐다 | 빈 페이지 또는 누적 `>= totalCount` |
| Server 목록 (서버 · ACG · NIC · 로그인 키) | `pageNo=1` (`pageSize=1000`) | 짧은 페이지. `pageNo=0` 은 문서와 달리 ACG·NIC 은 빈 페이지, 서버·로그인 키는 1 과 같다. 서버 목록의 `totalRows` 는 페이지 건수다 |
| PostgreSQL 서버 로그 | 페이징하지 않는다 — `pageNo` 없이 부르면 전량이 온다. 주면 **0-base** (`pageNo=1` 은 둘째 페이지) | - |

한쪽을 다른 쪽에 복사하면 첫 페이지를 두 번 읽거나 한 페이지를 빠뜨린다.

## S3 (Object Storage)

Object Storage는 apigw를 거치지 않는다. S3 호환 엔드포인트에 AWS SigV4로 접근하므로
`internal/api/client.go` 를 쓰지 말고 AWS SDK for Go v2 를 쓴다.

- 엔드포인트: `https://kr.object.ncloudstorage.com` (gov / private 변형 있음)
- region: `kr-standard` 고정
- 자격증명은 동일한 NCP Access Key / Secret Key를 사용

**알려진 함정**: NCP가 일부 응답(UploadPart 등)에 `Date: Thu, 01 Jan 1970 00:00:00 GMT`를 실어 보낸다.
응답 Date로 시계 오차를 자동 보정하는 SDK는 클라이언트가 1970년으로 오염되고, 이후 모든 요청이
`RequestTimeTooSkewed(403)`으로 죽는다. 응답 Date를 skew 보정 전에 걷어내는 미들웨어가 필요하다.

## 참조

- [인증키 / 시그니처 생성 가이드](https://api.ncloud-docs.com/docs/common-ncpapi)
  — LLM용 원문은 뒤에 `.md`: `https://api.ncloud-docs.com/docs/common-ncpapi.md`
- 전체 문서 인덱스: `https://api.ncloud-docs.com/llms.txt`
- 문서를 코드로 옮기는 절차: [`adding-a-service.md`](./adding-a-service.md)
