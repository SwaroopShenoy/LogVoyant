package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"runtime"
	"strings"
)

const maxKeyFile = 8 << 10

// NAME=value. A key that ends in = padding does not match.
var assignment = regexp.MustCompile(`^[A-Z][A-Z0-9_]*=[^=]`)

// readKeyFile returns the key that is the whole content of the file. Errors
// never include what was read.
func readKeyFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("--ai-key-file: %w", err)
	}
	defer f.Close()
	// Windows file modes say nothing about who can read a file.
	if info, err := f.Stat(); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		log.Printf("Warning: other users can access %s. Restrict it with: chmod 600 %s", path, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxKeyFile))
	if err != nil {
		return "", fmt.Errorf("--ai-key-file: %w", err)
	}
	// Editors on Windows may add a byte order mark.
	key := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	// A line from a .env file or a quoted value is not a key.
	if key == "" || strings.ContainsAny(key, " \t\r\n\"'") || assignment.MatchString(key) {
		return "", errors.New("--ai-key-file: the file must contain only the key")
	}
	return key, nil
}
