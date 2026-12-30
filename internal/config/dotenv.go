package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// LoadDotEnv reads KEY=VALUE lines from the file at path and sets each one
// as an environment variable, unless that variable is already set: values
// from the real environment always win, so `PORT=9000 go run ./cmd/server`
// still overrides the file.
//
// A missing file is not an error; LoadDotEnv then reports loaded=false.
//
// Supported syntax: blank lines and lines starting with # are ignored; an
// optional "export " prefix; values may be wrapped in single or double
// quotes; an unquoted value ends at " #" (an inline comment).
func LoadDotEnv(path string) (loaded bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	vars, err := parseDotEnv(f)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}

	for _, kv := range vars {
		if _, set := os.LookupEnv(kv.key); set {
			continue
		}
		if err := os.Setenv(kv.key, kv.value); err != nil {
			return false, fmt.Errorf("set %s: %w", kv.key, err)
		}
	}
	return true, nil
}

type envVar struct{ key, value string }

// parseDotEnv parses .env content into variables, in file order.
func parseDotEnv(r io.Reader) ([]envVar, error) {
	var vars []envVar
	sc := bufio.NewScanner(r)
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")

		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE, got %q", lineNo, sc.Text())
		}

		value, err := parseValue(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		vars = append(vars, envVar{key: key, value: value})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return vars, nil
}

// parseValue strips matching quotes from a value, or an inline comment
// from an unquoted one.
func parseValue(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	if q := v[0]; q == '"' || q == '\'' {
		end := strings.IndexByte(v[1:], q)
		if end < 0 {
			return "", fmt.Errorf("unterminated %c quote", q)
		}
		return v[1 : end+1], nil
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v, nil
}
