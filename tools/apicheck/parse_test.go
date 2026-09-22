package main

import "testing"

// 실제 문서에서 확인한 **형태**를 고정한다. 파서가 조용히 빗나가면 대조표 전체가 무의미해진다.
//
// 제목은 합성값이다. 검증 대상은 표 구분선·이스케이프·다중 행 같은 구조이고 한글 문장이
// 아니므로, 공식 문서의 텍스트를 fixture 로 들고 있을 이유가 없다 (docs/api-coverage/README.md
// §왜 기준선을 커밋하지 않나). slug 는 구조 설명에 필요해 실제 값을 쓴다.

func TestParseSingleMethodRow(t *testing.T) {
	p := ParsePage("secretmanager-getsecretlist", `---
title: "샘플 목록"
slug: "secretmanager-getsecretlist"
updated: 2026-09-17T09:16:59Z
---

# 샘플 목록

| 메서드 | URI |
| --- | --- |
| GET | /api/v1/secrets |

`+"```"+`
curl --location --request GET 'https://secretmanager.apigw.ntruss.com/api/v1/secrets?pageNo=0' \
--header 'x-ncp-apigw-timestamp: {Timestamp}'
`+"```"+`
`)

	want := Page{
		Slug: "secretmanager-getsecretlist", Kind: "endpoint",
		Title: "샘플 목록", Method: "GET", URI: "/api/v1/secrets",
		Host: "https://secretmanager.apigw.ntruss.com",
	}
	if p != want {
		t.Fatalf("\n  got  %+v\n  want %+v", p, want)
	}
}

// `GET \| POST` 는 칸이 둘이 아니라 "메서드가 둘" 이다.
func TestParseEscapedPipeIsNotACellBoundary(t *testing.T) {
	p := ParsePage("networking-vpc-vpcmanagement-getvpclist", `---
title: "샘플조회"
tags: ["VPC", "VPC Management"]
---
| 메서드 | URI |
| --- | --- |
| GET \| POST | /vpc/v2/getVpcList |
`)
	// 문서의 `\|` 이스케이프는 칸 구분자가 아니라 "또는" 이다 — 읽을 수 있는 형태로 되돌린다.
	if p.Method != "GET | POST" {
		t.Errorf("method = %q", p.Method)
	}
	if p.URI != "/vpc/v2/getVpcList" {
		t.Errorf("uri = %q", p.URI)
	}
	if p.Tags != "VPC, VPC Management" {
		t.Errorf("tags = %q", p.Tags)
	}
}

// NKS 는 리전마다 URI 가 달라 행이 여러 개다.
func TestParseMultiRowRegions(t *testing.T) {
	p := ParsePage("nks-getclusterlist", `---
title: "샘플 리전 목록"
tags: ["Cluster", "Kubernetes Service"]
---
| 메서드 | URI |
| --- | --- |
| GET | /vnks/v2/clusters (한국 리전) |
| GET | /vnks/sgn-v2/clusters (싱가포르 리전) |
| GET | /vnks/jpn-v2/clusters (일본 리전) |
`)
	if p.Method != "GET" {
		t.Errorf("method = %q — 같은 메서드는 한 번만 적는다", p.Method)
	}
	want := "/vnks/v2/clusters (한국 리전) ; /vnks/sgn-v2/clusters (싱가포르 리전) ; /vnks/jpn-v2/clusters (일본 리전)"
	if p.URI != want {
		t.Errorf("uri = %q", p.URI)
	}
}

// 표 구분선은 `| --- |` 와 `| :--- |` 두 형태가 섞여 있다.
func TestParseAlignedDivider(t *testing.T) {
	p := ParsePage("management-subaccount-suspendrole", `---
title: "샘플 상태 변경"
---
| 메서드 | URI |
| :--- | :--- |
| PUT | /api/v1/roles/{roleNo}/enable |
`)
	if p.URI != "/api/v1/roles/{roleNo}/enable" {
		t.Errorf("uri = %q", p.URI)
	}
}

// 문서 URI 에 U+200B 가 박혀 있다. 걷어내지 않으면 구현과 영원히 대조되지 않는다.
func TestParseStripsZeroWidthSpace(t *testing.T) {
	uri := "/api/v1/roles" + string(rune(zeroWidthSpace)) + "/{roleNo}/enable"
	p := ParsePage("x", "---\ntitle: \"x\"\n---\n| 메서드 | URI |\n| --- | --- |\n| PUT | "+uri+" |\n")
	if p.URI != "/api/v1/roles/{roleNo}/enable" {
		t.Fatalf("uri = %q (코드포인트 %v)", p.URI, []rune(p.URI))
	}
}

// 개요·릴리스노트는 메서드 표가 없다 — 엔드포인트로 세면 집계가 부풀려진다.
func TestParseDocPage(t *testing.T) {
	p := ParsePage("edge-overview", "---\ntitle: \"샘플 개요\"\ntags: [\"Global Edge\"]\n---\n\n본문\n")
	if p.Kind != "doc" || p.URI != "" {
		t.Fatalf("%+v", p)
	}
}

func TestParseIndex(t *testing.T) {
	got := ParseIndex(`# apidocs ncloud

## release/20260917

- [HOME](https://api.ncloud-docs.com/docs/home.md)
- [샘플 문서](https://api.ncloud-docs.com/docs/purge-request.md)
- [무시할 링크](https://example.com/other.md)
`)
	if len(got) != 2 || got["purge-request"] != "샘플 문서" || got["home"] != "HOME" {
		t.Fatalf("got %v", got)
	}
}

// 문서 사이트가 같은 표 칸을 HTML 목록으로도, 마크다운 목록으로도 렌더한다. 실제로 한 시간
// 사이에 바뀌는 것을 관측했다(security-kms-* 6개). 계약이 같으면 지문도 같아야 한다 —
// 아니면 check 가 렌더링 변경마다 거짓 경보를 낸다.
func TestParseNormalizesHTMLRemnantsInCells(t *testing.T) {
	head := "---\ntitle: \"샘플\"\n---\n| 메서드 | URI |\n"

	htmlForm := ParsePage("x", head+"| :--- | :--- | \n"+
		"| POST | <ul><li>signature v1: /keys/v1/{keyTag}/decrypt</li>"+
		"<li>signature v2: /keys/v2/{keyTag}/decrypt</li></ul> |\n")

	mdForm := ParsePage("x", head+"| --- | --- |\n"+
		"| POST | - signature v1: /keys/v1/{keyTag}/decrypt "+
		"- signature v2: /keys/v2/{keyTag}/decrypt |\n")

	want := "- signature v1: /keys/v1/{keyTag}/decrypt - signature v2: /keys/v2/{keyTag}/decrypt"
	if htmlForm.URI != want {
		t.Errorf("HTML 형식:\n  got  %q\n  want %q", htmlForm.URI, want)
	}
	if mdForm.URI != want {
		t.Errorf("마크다운 형식:\n  got  %q\n  want %q", mdForm.URI, want)
	}
	if htmlForm != mdForm {
		t.Errorf("두 렌더링이 다른 결과를 낸다:\n  %+v\n  %+v", htmlForm, mdForm)
	}
}

// 앵커 태그가 붙어도 메서드 칸은 그대로여야 한다.
func TestParseStripsInlineAnchors(t *testing.T) {
	p := ParsePage("x", "---\ntitle: \"샘플\"\n---\n| 메서드 | URI |\n| --- | --- |\n"+
		"| GET | /api/v1/keys<a name=\"keys\"></a> |\n")
	if p.URI != "/api/v1/keys" {
		t.Fatalf("uri = %q", p.URI)
	}
}
