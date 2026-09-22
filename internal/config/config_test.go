package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// 셸 환경변수가 파일보다 우선한다. CI 에서는 파일 없이 환경변수만으로 동작해야 한다.
func TestShellEnvWinsOverFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(FileVar, writeFile(t, dir, ".env", "NCLOUD_ACCESS_KEY=from-file\n"))
	t.Setenv("NCLOUD_ACCESS_KEY", "from-shell")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Get("NCLOUD_ACCESS_KEY", ""); got != "from-shell" {
		t.Errorf("got %q", got)
	}
}

// 빈 문자열은 미설정으로 취급한다 — 셸에서 `NCLOUD_ACCESS_KEY=` 로 키를 지우는 용법이 성립해야 한다.
func TestEmptyStringIsUnset(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(FileVar, writeFile(t, dir, ".env", "A=from-file\nB=\n"))
	t.Setenv("A", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// 셸의 빈 값은 파일로 내려간다
	if got := cfg.Get("A", "fallback"); got != "from-file" {
		t.Errorf("A = %q, want from-file", got)
	}
	// 파일의 빈 값은 기본값으로 내려간다
	if got := cfg.Get("B", "fallback"); got != "fallback" {
		t.Errorf("B = %q, want fallback", got)
	}
	if got := cfg.Get("MISSING", "fallback"); got != "fallback" {
		t.Errorf("MISSING = %q", got)
	}
}

func TestParse(t *testing.T) {
	dir := t.TempDir()
	body := "" +
		"# 주석\n" +
		"\n" +
		"  PLAIN = value  \n" +
		"DQ=\"quoted\"\n" +
		"SQ='quoted'\n" +
		"NOEQ\n" +
		"WITH_EQ=a=b\n" +
		"EMPTY=\n" +
		"  # 들여쓴 주석\n" +
		"TRIPLE=\"\"\"\n"
	t.Setenv(FileVar, writeFile(t, dir, ".env", body))

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"PLAIN":   "value",
		"DQ":      "quoted",
		"SQ":      "quoted",
		"WITH_EQ": "a=b", // 첫 '=' 로만 쪼갠다
		"TRIPLE":  `"`,   // 양끝에서 한 겹만 벗긴다
	} {
		if got := cfg.Get(key, "<none>"); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if got := cfg.Get("NOEQ", "<none>"); got != "<none>" {
		t.Errorf("'=' 없는 줄을 읽었다: %q", got)
	}
}

// 명시 지정 파일은 없으면 에러다 — 오설정을 조용히 넘기지 않는다.
func TestExplicitFileMustExist(t *testing.T) {
	t.Setenv(FileVar, filepath.Join(t.TempDir(), "nope"))

	if _, err := Load(); err == nil {
		t.Fatal("에러를 기대했다")
	}
}

// 자동 탐색 위치는 없어도 조용히 넘어간다.
func TestAutoLocationsAreOptional(t *testing.T) {
	t.Setenv(FileVar, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Path() != "" {
		t.Errorf("파일을 찾았다: %q", cfg.Path())
	}
}

// cwd 의 .env 가 XDG 위치보다 우선한다.
func TestCwdEnvBeatsXDG(t *testing.T) {
	xdg := t.TempDir()
	writeFile(t, xdg, "ncp/env", "A=from-xdg\n")
	cwd := t.TempDir()
	writeFile(t, cwd, ".env", "A=from-cwd\n")

	t.Setenv(FileVar, "")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("A", "")
	t.Chdir(cwd)

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Get("A", ""); got != "from-cwd" {
		t.Errorf("A = %q, want from-cwd", got)
	}
}

func TestXDGFallback(t *testing.T) {
	xdg := t.TempDir()
	writeFile(t, xdg, "ncp/env", "A=from-xdg\n")

	t.Setenv(FileVar, "")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("A", "")
	t.Chdir(t.TempDir())

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Get("A", ""); got != "from-xdg" {
		t.Errorf("A = %q, want from-xdg", got)
	}
}

// 에러 문장이 실제 탐색 위치를 지목해야 한다 — "설정 파일" 만으로는 어디에 쓸지 알 수 없다.
func TestRequireNamesLocations(t *testing.T) {
	t.Setenv(FileVar, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("NCLOUD_ACCESS_KEY", "")
	t.Chdir(t.TempDir())

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	_, err = cfg.Require("NCLOUD_ACCESS_KEY")
	if err == nil {
		t.Fatal("에러를 기대했다")
	}
	for _, want := range []string{"NCLOUD_ACCESS_KEY missing", "$NCP_ENV_FILE", "./.env", "~/.config/ncp/env"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q 가 없다: %s", want, err.Error())
		}
	}
}
