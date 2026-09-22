// 설정 로더 — 셸 환경변수 우선, 없으면 설정 파일 하나.
//
// 탐색 순서는 `$NCP_ENV_FILE` → `./.env` → `~/.config/ncp/env` 이고, 처음 찾은 파일만 읽는다.
//
// 의존성을 더하지 않는 이유: 주석 무시·따옴표 제거 수준이면 충분하다.

package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FileVar 로 지정한 파일은 없으면 에러다. 자동 탐색 위치는 없어도 조용히 넘어간다 —
// 셸 환경변수만으로 쓰는 CI 경로를 막지 않기 위해서다.
const FileVar = "NCP_ENV_FILE"

// 에러 문장이 실제 탐색 위치를 지목한다 — "설정 파일" 만으로는 어디에 쓸지 알 수 없다.
const fileLocations = "$" + FileVar + ", ./.env, ~/.config/ncp/env"

type Config struct {
	file map[string]string
	path string
}

func Load() (*Config, error) {
	path, explicit, err := locate()
	if err != nil {
		return nil, err
	}
	if path == "" {
		return &Config{file: map[string]string{}}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if explicit {
			return nil, fmt.Errorf("%s 를 읽을 수 없다: %w", FileVar, err)
		}
		return &Config{file: map[string]string{}}, nil
	}
	defer f.Close()
	return &Config{file: parse(f), path: path}, nil
}

// Path 는 읽은 설정 파일 경로다. 파일이 없었으면 빈 문자열이다.
func (c *Config) Path() string { return c.path }

// Get 은 빈 문자열을 미설정으로 취급한다 — 셸에서 `NCLOUD_ACCESS_KEY=` 로 키를 지우는 용법이
// 성립해야 한다.
func (c *Config) Get(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if v := c.file[key]; v != "" {
		return v
	}
	return fallback
}

func (c *Config) Require(key string) (string, error) {
	if v := c.Get(key, ""); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("%s missing — 셸 환경변수나 설정 파일(%s)에 설정 (.env.example 참조)", key, fileLocations)
}

func locate() (path string, explicit bool, err error) {
	if p := os.Getenv(FileVar); p != "" {
		return p, true, nil
	}
	if _, err := os.Stat(".env"); err == nil {
		return ".env", false, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false, nil
		}
		dir = filepath.Join(home, ".config")
	}
	p := filepath.Join(dir, "ncp", "env")
	if _, err := os.Stat(p); err == nil {
		return p, false, nil
	}
	return "", false, nil
}

func parse(f *os.File) map[string]string {
	out := map[string]string{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.Index(line, "=")
		if i < 0 {
			continue
		}
		out[strings.TrimSpace(line[:i])] = unquote(strings.TrimSpace(line[i+1:]))
	}
	return out
}

// 따옴표는 양끝에서 한 겹만 벗긴다. 전부 벗기면 `"""` 같은 값이 달라진다.
func unquote(s string) string {
	quote := func(b byte) bool { return b == '"' || b == '\'' }
	if len(s) > 0 && quote(s[0]) {
		s = s[1:]
	}
	if len(s) > 0 && quote(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}
