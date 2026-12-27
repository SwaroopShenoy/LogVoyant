package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("\ufeffsecret-value\r\n")
	if key, err := readKeyFile(path); err != nil || key != "secret-value" {
		t.Errorf("%q %v", key, err)
	}
	for _, bad := range []string{"", "  \n", "GROQ_API_KEY = secret-value", "secret-value\nsecond", "GROQ_API_KEY=secret-value", `"secret-value"`} {
		write(bad)
		if _, err := readKeyFile(path); err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
