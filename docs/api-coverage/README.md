# API 대조표

NCP 공식 API 문서와 이 CLI 의 구현 현황을 기계적으로 대조한다. 답하려는 질문은 셋이다.

1. 우리가 어떤 API 를 구현했고 무엇이 빠졌나
2. 다음에 무엇을 붙일 수 있나
3. 공식 문서가 바뀌었을 때 우리 구현이 어긋났는지 어떻게 아나

도구는 `tools/apicheck` 다. CLI 바이너리(`ncp`)와 별개이며 커맨드를 늘리지 않는다.

```sh
go run ./tools/apicheck report                        # 커밋된 파일만 읽어 집계 (네트워크 없음)
go run ./tools/apicheck check                         # 문서를 다시 긁어 변경만 보고 (변경 있으면 exit 1)
go run ./tools/apicheck sync                          # 변경을 파일에 반영
go run ./tools/apicheck sync -full -cache /tmp/ncp-md # 색인 전체 재수집 (3천여 요청)
```

## 파일

| 파일 | 커밋 | 누가 쓰나 | 내용 |
|---|---|---|---|
| `services.tsv` | O | 사람 | 추적 대상 서비스 정의 — `service`, `hosts`, `slugs`, `note` |
| `coverage.tsv` | O | `sync` + 사람 | 추적 서비스 엔드포인트의 구현 상태 — `slug`, `service`, `status`, `command`, `note` |
| `inventory.tsv` | **X** | `sync` | 변경 감지 기준선 — `slug`, `kind`, `service`, `host`, `digest` |

`inventory.tsv` 는 `.gitignore` 에 있다. 처음 받았으면 한 번 만들어야 한다.

```sh
go run ./tools/apicheck sync -full -cache /tmp/ncp-md   # 3천여 요청, 수 분
```

없어도 `report` 는 커버리지 집계를 내고, 문서 전체 규모와 미추적 host 통계만 생략한다.

## 왜 기준선을 커밋하지 않나

문서에서 뽑은 제목·URI 는 네이버클라우드의 콘텐츠다. 서비스 이용약관 제26조 ⑫ 는 서비스
웹사이트의 콘텐츠와 "데이터 컴필레이션(data compilations)" 을 회사 자산으로 정하고, 고객의
콘텐츠 사용권한에 **"데이터 마이닝, 로봇이나 이와 유사한 데이터 수집 및 추출 도구의 사용"이
포함되지 않는다**고 명시한다.

그래서 커밋하는 것은 slug·우리 분류·지문뿐이다. `digest` 는 `kind|tags|title|method|uri|host`
의 sha256 앞 8바이트라 변경은 잡히지만 원문은 복원되지 않는다. 원문이 필요하면 slug 로 문서를
열거나(`https://api.ncloud-docs.com/docs/<slug>.md`) `-cache` 디렉터리를 본다.

`coverage.tsv` 는 커밋되는 유일한 생성물이며 생성과 수작업이 섞여 있다. `sync` 는 `slug` 를 키로 사람이 채운
`status`·`command`·`note` 를 **보존**하고, 새 엔드포인트만 `unclassified` 로 추가한다. 문서에서
사라진 행은 떨어뜨린다 — 그 기록은 git diff 다.

### `service`

`services.tsv` 판정 결과다. `sync` 가 채우므로 손으로 고치지 않는다. 이 열이 있어서 `report`
가 로컬 기준선 없이도 서비스별 집계를 낸다.

### `kind`

| 값 | 뜻 |
|---|---|
| `endpoint` | `\| 메서드 \| URI \|` 표가 있는 API 스펙 페이지 |
| `doc` | 개요·릴리스노트·데이터타입 등 설명 문서 |
| `unfetched` | 색인에는 있으나 아직 원문을 내려받지 않았다 (`sync -full` 로 채운다) |

### `status`

| 값 | 뜻 |
|---|---|
| `implemented` | CLI 커맨드가 이 엔드포인트를 그대로 호출한다 |
| `partial` | 일부만 — `note` 에 무엇이 빠졌는지 적는다 |
| `not-implemented` | 아직 안 붙였다. 붙일 수 있다 |
| `out-of-scope` | 의도적으로 안 붙인다. `note` 에 **이유**를 적는다 |
| `unclassified` | `sync` 가 새로 발견했다. 사람이 판정해야 한다 |

`unclassified` 가 남아 있으면 `check` 가 실패한다. 새 API 가 조용히 묻히지 않게 하는 장치다.

## 서비스 소속 판정

엔드포인트의 소속은 **요청 예시 curl 의 host** 로 판정한다. 나머지 두 후보는 믿을 수 없다.

- **slug 는 서비스 prefix 를 보장하지 않는다.** Global Edge 의 퍼지는 `purge-request`, 프로필은
  `profile-listing` 이다. `edge-` 로 훑으면 20개 중 5개를 놓친다.
- **frontmatter 의 `tags` 는 희소하다.** Global Edge 20개 페이지 중 5개에만 있고, Secret Manager
  페이지에는 아예 없다.

예외 둘을 `slugs` 열로 처리한다.

- **VPC 는 전용 host 가 없다.** 공통 API host(`ncloud.apigw.ntruss.com`)를 Server·ACG 등 수백 개
  페이지와 공유하므로 host 가 맞아도 slug 로 좁혀야 한다.
- **개요·데이터타입 페이지에는 요청 예시가 없다.** host 를 알 수 없어 slug 로만 판정한다.

규칙: host 를 아는 페이지는 `hosts` 가 맞고 `slugs`(있으면)도 맞아야 한다. host 를 모르는
페이지는 `slugs` 로만 판정한다.

## 워크플로우

### 주기 점검 — 문서가 바뀌었나

```sh
go run ./tools/apicheck check
```

추적 서비스 페이지와 색인 신규 페이지만 내려받으므로 가볍다. 보고하는 것은 다섯 가지다.

```text
문서에 새로 생긴 페이지          색인에 slug 가 추가됐다
문서에서 사라진 페이지            색인에서 slug 가 빠졌다 (통합·폐기)
엔드포인트 계약이 바뀐 페이지      지문이 달라졌다 — 제목·메서드·URI·host 중 뭔가 바뀌었다
분류가 필요한 엔드포인트          추적 서비스에 새 API 가 생겼다
coverage 에만 남은 slug          문서에 없는데 우리가 들고 있다
```

`updated` 필드는 쓰지 않는다. 사이트 전체가 릴리스마다 같은 시각으로 재생성되어 페이지별
변경 신호가 아니다. 그래서 제목·메서드·URI·host 를 직접 비교한다.

### 변경 반영

```sh
go run ./tools/apicheck sync
git diff docs/api-coverage/
```

`git diff docs/api-coverage/coverage.tsv` 가 리뷰 단위다 (`inventory.tsv` 는 커밋되지 않으므로
diff 에 안 뜬다). "엔드포인트 계약이 바뀐 페이지" 가 나왔다면 `check` 가 함께 찍어 주는 문서
주소를 열어 구현과 대조한다 — 지문만으로는 무엇이 어떻게 바뀌었는지 알 수 없다. 새 엔드포인트는 `coverage.tsv` 에서 `unclassified` → 판정으로 고친다.

### 새 API 를 구현할 때

1. `report` 로 `not-implemented` 를 보고 대상을 고른다
2. `docs/adding-a-service.md` 절차를 따라 구현한다
3. `coverage.tsv` 의 해당 행을 `implemented` + `command` 로 고친다

### 새 서비스를 추적 대상에 넣을 때

1. 그 서비스 API 의 host 를 확인한다 (아무 스펙 페이지의 요청 예시 curl)
2. `services.tsv` 에 한 줄 추가한다. host 가 다른 서비스와 겹치면 `slugs` 로 좁힌다
3. `sync` 를 돌린다 — 그 서비스 엔드포인트가 `unclassified` 로 들어온다
4. 판정해서 채운다

### 전수 재조사

처음 받았을 때, 색인 구조가 바뀌었을 때, `unfetched` 가 남아 있을 때, host 기준 분류를 다시
잡을 때 한다.

```sh
go run ./tools/apicheck sync -full -cache /tmp/ncp-md
```

`-cache` 는 원문을 디스크에 남겨 재실행을 싸게 만든다. 캐시를 비워도 결과는 같다.

## 함정

- **rate limit.** concurrency 12 로 전수 수집하면 429 가 쏟아진다. 6 으로 맞추고 429·5xx 는
  지수 백오프로 재시도한다. 한 페이지라도 실패하면 `sync` 는 파일을 쓰지 않는다 — 부분 결과가
  커밋되면 그다음 `check` 가 거짓 변경을 보고한다.
- **URI 에 zero-width space 가 박혀 있다.** `management-subaccount-suspendrole` 의 URI 는
  `/api/v1/roles` 와 `/{roleNo}` 사이에 U+200B 를 갖고 있다. 파서가 걷어내지 않으면 구현과
  영원히 대조되지 않는다.
- **표 구분선이 두 형태다.** `| --- |` 와 `| :--- |` 가 섞여 있다.
- **`\|` 는 칸 구분자가 아니다.** `GET \| POST` 는 "메서드가 둘" 이라는 뜻이다.
- **리전마다 URI 가 다른 서비스는 표 행이 여러 개다.** NKS 가 그렇다. `uri` 열에 ` ; ` 로 잇는다.
- **문서가 틀린 경우가 있다.** `edge-information` 은 상세 조회를 `/api/v1/cdn-edge/{edgeId}`
  단수형으로 적어 두었지만 실제로는 404 다. 대조표는 문서를 그대로 옮기고, 구현이 다른 이유는
  `coverage.tsv` 의 `note` 에 적는다. 문서와 구현이 다를 때 **실호출로 확인한 쪽이 맞다.**
