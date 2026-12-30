package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDotEnv(t *testing.T) {
	input := `
# a comment
PLAIN=value
SPACED = value with spaces
export EXPORTED=yes
DOUBLE="quoted # not a comment"
SINGLE='single'
INLINE=value # trailing comment
EMPTY=
EQUALS=a=b=c
`
	got, err := parseDotEnv(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parseDotEnv: %v", err)
	}

	want := []envVar{
		{"PLAIN", "value"},
		{"SPACED", "value with spaces"},
		{"EXPORTED", "yes"},
		{"DOUBLE", "quoted # not a comment"},
		{"SINGLE", "single"},
		{"INLINE", "value"},
		{"EMPTY", ""},
		{"EQUALS", "a=b=c"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d vars %v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("var %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseDotEnv_Errors(t *testing.T) {
	tests := map[string]string{
		"no equals sign":     "JUSTAKEY",
		"empty key":          "=value",
		"space in key":       "MY KEY=value",
		"unterminated quote": `KEY="open`,
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseDotEnv(strings.NewReader("OK=1\n" + input))
			if err == nil {
				t.Fatalf("parseDotEnv(%q) succeeded, want an error", input)
			}
			if !strings.Contains(err.Error(), "line 2") {
				t.Errorf("error %q does not name the line", err)
			}
		})
	}
}

func TestLoadDotEnv_SetsUnsetVariablesOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := "DOTENV_TEST_NEW=from-file\nDOTENV_TEST_EXISTING=from-file\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DOTENV_TEST_EXISTING", "from-env")
	t.Setenv("DOTENV_TEST_NEW", "") // registers cleanup; unset it below
	os.Unsetenv("DOTENV_TEST_NEW")

	loaded, err := LoadDotEnv(path)
	if err != nil || !loaded {
		t.Fatalf("LoadDotEnv = %v, %v; want true, nil", loaded, err)
	}
	if got := os.Getenv("DOTENV_TEST_NEW"); got != "from-file" {
		t.Errorf("DOTENV_TEST_NEW = %q, want from-file", got)
	}
	if got := os.Getenv("DOTENV_TEST_EXISTING"); got != "from-env" {
		t.Errorf("DOTENV_TEST_EXISTING = %q, want the real environment to win", got)
	}
}

func TestLoadDotEnv_MissingFileIsNotAnError(t *testing.T) {
	loaded, err := LoadDotEnv(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil || loaded {
		t.Fatalf("LoadDotEnv = %v, %v; want false, nil", loaded, err)
	}
}

func TestLoadDotEnv_InvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("not valid\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadDotEnv(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("LoadDotEnv error = %v, want one naming the file", err)
	}
}

func TestLoadDotEnv_Unreadable(t *testing.T) {
	// A directory can be opened but not read as a file.
	if _, err := LoadDotEnv(t.TempDir()); err == nil {
		t.Fatal("LoadDotEnv on a directory succeeded, want an error")
	}
}
