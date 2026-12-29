// Package env reads settings from environment variables.
package env

import (
	"log/slog"
	"os"
	"strconv"
	"time"
)

// String returns the variable or its default.
func String(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Int returns the variable as a positive integer, or its default.
func Int(key string, def int) int {
	return parse(key, def, func(s string) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n > 0
	})
}

// Duration returns the variable as a positive duration, or its default.
func Duration(key string, def time.Duration) time.Duration {
	return parse(key, def, func(s string) (time.Duration, bool) {
		d, err := time.ParseDuration(s)
		return d, err == nil && d > 0
	})
}

func parse[T any](key string, def T, fn func(string) (T, bool)) T {
	s := os.Getenv(key)
	if s == "" {
		return def
	}
	v, ok := fn(s)
	if !ok {
		slog.Error("invalid setting", "key", key, "value", s)
		os.Exit(2)
	}
	return v
}
