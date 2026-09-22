package output

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// Emit 은 두 출력 경로의 유일한 분기점이다. 한쪽이 다른 쪽으로 새면 --json 파서가 깨지거나
// 사람 출력이 사라진다.

func TestEmitRendersHumanByDefault(t *testing.T) {
	var buf bytes.Buffer
	rendered := 0
	if err := Emit(&buf, false, map[string]any{"a": 1}, func(w io.Writer) {
		rendered++
		w.Write([]byte("사람용\n"))
	}); err != nil {
		t.Fatal(err)
	}
	if rendered != 1 {
		t.Fatalf("render 호출 %d회", rendered)
	}
	if buf.String() != "사람용\n" {
		t.Fatalf("got %q", buf.String())
	}
}

func TestEmitJSONSkipsRender(t *testing.T) {
	var buf bytes.Buffer
	rendered := 0
	if err := Emit(&buf, true, map[string]any{"a": 1}, func(w io.Writer) {
		rendered++
		w.Write([]byte("사람용\n"))
	}); err != nil {
		t.Fatal(err)
	}
	// render 가 함께 돌면 사람용 텍스트가 JSON 앞뒤에 섞여 stdout 이 파싱 불가가 된다
	if rendered != 0 {
		t.Fatalf("--json 에서 render 가 %d회 불렸다", rendered)
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("%v (출력: %q)", err, buf.String())
	}
}

// 스칼라 페이로드(엣지 status, kubeconfig 원문)도 JSON 문서여야 한다 — 맨몸 문자열은 JSON 이 아니다.
func TestEmitSerializesScalar(t *testing.T) {
	var buf bytes.Buffer
	if err := Emit(&buf, true, "RUNNING", func(io.Writer) {}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil || got != "RUNNING" {
		t.Fatalf("got %q err %v", buf.String(), err)
	}
}

// encoding/json 기본값은 HTML 문자를 escape 한다. --json 출력은 원문을 보존해야 한다.
func TestEmitDoesNotEscapeHTML(t *testing.T) {
	var buf bytes.Buffer
	if err := Emit(&buf, true, map[string]string{"v": `a&b<c>`}, func(io.Writer) {}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `a&b<c>`) {
		t.Fatalf("escape 되었다: %s", buf.String())
	}
}

// 큰 정수 타임스탬프가 float64 를 거치면 1.753065580243e+12 가 된다.
func TestEmitPreservesLargeIntegers(t *testing.T) {
	var v any
	dec := json.NewDecoder(strings.NewReader(`{"registerDate":1753065580243}`))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Emit(&buf, true, v, func(io.Writer) {}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "1753065580243") {
		t.Fatalf("정밀도가 손실됐다: %s", buf.String())
	}
}
