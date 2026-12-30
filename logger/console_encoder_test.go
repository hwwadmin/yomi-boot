package logger

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestConsoleRecordIsolation(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(newConsoleHandler(&buf, slog.LevelInfo))
	l.InfoContext(context.Background(), "first-line", "traceparent", "first-trace")
	if !strings.Contains(buf.String(), "first-line") || !strings.Contains(buf.String(), "first-trace") {
		t.Fatal(buf.String())
	}
	buf.Reset()
	l.Info("second-line", "traceparent", "second-trace", "arr", []string{"a"}, "obj", map[string]int{"k": 1})
	got := buf.String()
	if strings.Contains(got, "first-") || !strings.Contains(got, "second-line") || !strings.Contains(got, "second-trace") || !strings.Contains(got, "caller=") {
		t.Fatal(got)
	}
}
