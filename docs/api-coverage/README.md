# API 대조표

NCP 공식 API 문서의 slug 기준으로 이 CLI 의 구현 현황과 미구현 대상을 기록한다.

1. 어떤 API 를 구현했고 무엇이 빠졌는지
2. 다음에 무엇을 붙일 수 있는지
3. 문서와 실호출 동작이 달랐던 지점의 기록

집계 도구는 `tools/apicheck` 다. CLI 바이너리(`ncp`)와 별개이며 네트워크 요청 없이 커밋된 TSV 만 읽는다.

```sh
go run ./tools/apicheck report   # 서비스별 구현 현황 집계 (네트워크 없음)
```

## 파일

| 파일 | 커밋 | 내용 |
|---|---|---|
| `services.tsv` | O | 추적 대상 서비스 정의 — `service`, `hosts`, `slugs`, `note` |
| `coverage.tsv` | O | 추적 서비스 엔드포인트의 구현 상태 — `slug`, `service`, `status`, `command`, `note` |

## 왜 원문 제목·URI 를 커밋하지 않나

공식 문서의 제목·설명·URI 표는 네이버클라우드의 콘텐츠다. 네이버클라우드 플랫폼 서비스 이용약관
제26조 ⑫ 는 서비스 웹사이트의 콘텐츠와 데이터 컴필레이션을 회사 자산으로 정하고, 고객의
콘텐츠 사용권한에 데이터 마이닝·로봇이나 유사한 데이터 수집·추출 도구의 사용이 포함되지 않는다고
명시한다.

그래서 이 저장소는 문서 원문이나 자동 수집 산출물을 포함하지 않고, `slug`·직접 분류한 상태·CLI
커맨드 매핑·실호출 검증 메모만 커밋한다. 원문 스펙은 공식 사이트
(`https://api.ncloud-docs.com/docs/<slug>`)에서 직접 확인한다.

### `status`

| 값 | 뜻 |
|---|---|
| `implemented` | CLI 커맨드가 이 엔드포인트를 그대로 호출한다 |
| `partial` | 일부만 — `note` 에 무엇이 빠졌는지 적는다 |
| `not-implemented` | 아직 안 붙였다. 붙일 수 있다 |
| `out-of-scope` | 의도적으로 안 붙인다. `note` 에 **이유**를 적는다 |
| `unclassified` | 아직 분류하지 않은 엔드포인트 |

## 갱신 절차

### 새 API 를 구현할 때

1. `go run ./tools/apicheck report` 와 `coverage.tsv` 의 `not-implemented` 행으로 대상을 고른다
2. `docs/adding-a-service.md` 절차를 따라 구현하고 실호출로 검증한다
3. `coverage.tsv` 의 해당 행을 `implemented`(또는 `partial`) + `command` + `note` 로 고친다

### 새 서비스를 추가할 때

1. 공식 API 문서에서 서비스의 host 와 slug 패턴을 확인한다
2. `services.tsv` 에 한 줄 추가한다
3. 구현 또는 추적할 엔드포인트 행을 `coverage.tsv` 에 추가하고 `go run ./tools/apicheck report` 로 집계를 확인한다

## 참고

- **문서와 실호출이 다른 경우가 있다.** 예를 들어 `edge-information` 은 문서에 단수형
  `/api/v1/cdn-edge/{edgeId}` 로 적혀 있지만 실제로는 404 이고 복수형 `/api/v1/cdn-edges/{edgeId}` 가
  200 이다. 이런 차이는 `coverage.tsv` 의 `note` 에 실호출 근거와 함께 적는다.
