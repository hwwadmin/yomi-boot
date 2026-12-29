// Package logger 配置与滚动单元测试
//
// @author zwei
package logger

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/traceid"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type logArray struct{}

func (logArray) MarshalLogArray(enc zapcore.ArrayEncoder) error {
	enc.AppendString("a")
	return nil
}

type logObject struct{}

func (logObject) MarshalLogObject(enc zapcore.ObjectEncoder) error {
	enc.AddString("k", "v")
	return nil
}

// testRotation 返回测试用滚动配置
func testRotation() RotationConfig {
	return RotationConfig{
		MaxSizeMB:     50,
		RetentionDays: 3,
		MaxBackups:    30,
		MaxTotalMB:    2048,
	}
}

// TestConfig_Normalize_RequiresRotation 验证 Normalize 要求 Rotation 配置
func TestConfig_Normalize_RequiresRotation(t *testing.T) {
	cfg := Config{}
	if err := cfg.Normalize(); err == nil {
		t.Fatal("expected rotation required error")
	}
	cfg.Rotation = testRotation()
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if cfg.Dir != "logs" || cfg.Level != "info" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if !cfg.ConsoleEnabledOrDefault() || !cfg.AsyncEnabledOrDefault() {
		t.Fatal("console/async should default enabled")
	}
	if cfg.AsyncQueueSize != 4096 {
		t.Fatalf("async_queue_size default want 4096, got %d", cfg.AsyncQueueSize)
	}
	if !cfg.Access.EnabledOrDefault() {
		t.Fatal("access should default enabled")
	}
	if cfg.Access.SampleRate != 1 {
		t.Fatalf("sample_rate default want 1, got %v", cfg.Access.SampleRate)
	}
}

// TestAccessConfig_SampleRateOrDefault 验证 SampleRateOrDefault 默认值与边界
func TestAccessConfig_SampleRateOrDefault(t *testing.T) {
	cases := []struct {
		in   float64
		want float64
	}{
		{0, 1},
		{-1, 1},
		{1.5, 1},
		{1, 1},
		{0.1, 0.1},
	}
	for _, tc := range cases {
		got := (AccessConfig{SampleRate: tc.in}).SampleRateOrDefault()
		if got != tc.want {
			t.Fatalf("in=%v want %v got %v", tc.in, tc.want, got)
		}
	}
}

// TestConfig_Normalize_ReservedFields 验证 Normalize 拒绝保留字段
func TestConfig_Normalize_ReservedFields(t *testing.T) {
	cfg := Config{
		Rotation: testRotation(),
		Fields:   map[string]string{traceid.Traceparent: "x"},
	}
	if err := cfg.Normalize(); err == nil {
		t.Fatal("expected reserved field error")
	}
}

// TestInitLogger_AccessCreateFailureStopsSink 验证 access 目录创建失败时返回错误并停掉已启动的控制台协程
func TestInitLogger_AccessCreateFailureStopsSink(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := runtime.NumGoroutine()
	hubBefore := defaultHub.Load()
	closeFn, err := InitLogger("test-svc", "test", Config{
		Dir:      blocker,
		Level:    "info",
		Rotation: testRotation(),
	}, nil)
	if err == nil {
		if closeFn != nil {
			_ = closeFn()
		}
		t.Fatal("期望 access 目录创建失败")
	}
	if !strings.Contains(err.Error(), "初始化 access 日志失败") {
		t.Fatalf("错误应说明 access 初始化失败，实际 %v", err)
	}
	if closeFn != nil {
		t.Fatal("失败时不应返回清理函数")
	}
	if defaultHub.Load() != hubBefore {
		t.Fatal("失败的初始化替换了当前日志枢纽")
	}

	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() != before {
		if time.Now().After(deadline) {
			t.Fatalf("控制台协程未停：之前 %d，现在 %d", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFileSplit_ELKFieldsAndStaticFields 验证 info/access/error 分文件及 ELK 字段
func TestFileSplit_ELKFieldsAndStaticFields(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
		Fields: map[string]string{
			"country_code": "pk",
			"instance_id":  "i-test",
			"empty_skip":   "",
		},
	}
	closeFn, err := InitLogger("test-svc", "test", cfg, nil)
	if err != nil {
		t.Fatalf("InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	ctx := context.Background()
	Info(ctx, "business event", "module", "demo")
	Access(ctx, "http request completed", "method", "GET", "path", "/api/ping", "status", 200)
	Error(ctx, "boom", "error_type", "test")
	_ = Sync()

	infoPath := filepath.Join(dir, "info", "info.log")
	accessPath := filepath.Join(dir, "access", "access.log")
	errorPath := filepath.Join(dir, "error", "error.log")

	assertFileContains(t, infoPath, "business event")
	assertFileNotContains(t, infoPath, "http request completed")
	assertFileContains(t, accessPath, "http request completed")
	assertFileContains(t, errorPath, "boom")

	assertJSONField(t, accessPath, "log_type", "access")
	assertJSONField(t, infoPath, "log_type", "info")
	assertJSONField(t, errorPath, "log_type", "error")

	assertJSONField(t, infoPath, "message", "business event")
	assertJSONField(t, infoPath, "level", "info")
	assertFileNotContains(t, infoPath, `"traceparent"`)
	assertFileNotContains(t, infoPath, `"trace_id"`)
	assertFileNotContains(t, infoPath, `"span_id"`)
	assertJSONField(t, infoPath, "country_code", "pk")
	assertJSONField(t, infoPath, "instance_id", "i-test")
	assertFileNotContains(t, infoPath, `"msg"`)
	assertFileNotContains(t, infoPath, "empty_skip")
}

// TestTraceparentField_ContextWinsOrCallerKept 验证没有链路时保留调用方的 traceparent，有链路时用上下文的那串
func TestTraceparentField_ContextWinsOrCallerKept(t *testing.T) {
	dir := t.TempDir()
	closeFn, err := InitLogger("test-svc", "test", Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
	}, nil)
	if err != nil {
		t.Fatalf("InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	callerTP := "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"
	contextTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	Info(context.Background(), "from caller", traceid.Traceparent, callerTP)
	ctx := traceid.ContextWithTraceparent(context.Background(), contextTP)
	Info(ctx, "from context", traceid.Traceparent, callerTP)
	Info(context.Background(), "blank skipped", traceid.Traceparent, "  ")
	_ = Sync()

	infoPath := filepath.Join(dir, "info", "info.log")
	lines := readLines(t, infoPath)
	if len(lines) < 3 {
		t.Fatalf("日志行数 = %d，内容 %v", len(lines), lines)
	}
	if !strings.Contains(lines[0], `"traceparent":"`+callerTP+`"`) || !strings.Contains(lines[0], "from caller") {
		t.Fatalf("没有链路时应留下调用方的 traceparent: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"traceparent":"`+contextTP+`"`) || strings.Contains(lines[1], callerTP) {
		t.Fatalf("有链路时应只用上下文的 traceparent: %s", lines[1])
	}
	if strings.Contains(lines[2], `"traceparent"`) {
		t.Fatalf("空白 traceparent 不应写入: %s", lines[2])
	}
}

// readLines 读出日志文件的非空行
func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var lines []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestFileRotator_SizeRotate 验证按大小滚动生成历史文件
func TestFileRotator_SizeRotate(t *testing.T) {
	dir := t.TempDir()
	rot, err := NewFileRotator(RotatorOptions{
		RootDir:       dir,
		LogType:       "info",
		MaxSizeMB:     1,
		RetentionDays: 3,
		MaxBackups:    10,
		MaxTotalMB:    100,
		Compress:      false,
		Timezone:      "Asia/Singapore",
	})
	if err != nil {
		t.Fatalf("NewFileRotator: %v", err)
	}
	defer func() { _ = rot.Close() }()

	rot.mu.Lock()
	rot.maxSizeBytes = 64
	rot.mu.Unlock()

	payload := strings.Repeat("x", 40) + "\n"
	if _, err := rot.Write([]byte(payload)); err != nil {
		t.Fatalf("write1: %v", err)
	}
	if _, err := rot.Write([]byte(payload)); err != nil {
		t.Fatalf("write2: %v", err)
	}
	if _, err := rot.Write([]byte(payload)); err != nil {
		t.Fatalf("write3: %v", err)
	}
	_ = rot.Sync()

	entries, err := os.ReadDir(filepath.Join(dir, "info"))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	var hasHistory bool
	today := time.Now().In(rot.location).Format("20060102")
	for _, e := range entries {
		name := e.Name()
		if name == "info.log" {
			continue
		}
		if strings.HasPrefix(name, today+"-") && strings.HasSuffix(name, ".log") {
			hasHistory = true
		}
	}
	if !hasHistory {
		t.Fatalf("expected history file, entries=%v", names(entries))
	}
}

// TestFileRotator_RenameFailureKeepsWriting 验证改名失败只丢掉这一笔，下一笔仍能滚动。
func TestFileRotator_RenameFailureKeepsWriting(t *testing.T) {
	dir := t.TempDir()
	rot, err := NewFileRotator(RotatorOptions{
		RootDir:       dir,
		LogType:       "info",
		MaxSizeMB:     1,
		RetentionDays: 3,
		MaxBackups:    10,
		MaxTotalMB:    100,
		Compress:      false,
		Timezone:      "Asia/Singapore",
	})
	if err != nil {
		t.Fatalf("NewFileRotator: %v", err)
	}
	defer func() { _ = rot.Close() }()

	rot.mu.Lock()
	rot.maxSizeBytes = 64
	rot.mu.Unlock()

	payload := []byte(strings.Repeat("x", 40) + "\n")
	if _, err := rot.Write(payload); err != nil {
		t.Fatalf("write1: %v", err)
	}

	today := time.Now().In(rot.location).Format("20060102")
	logDir := filepath.Join(dir, "info")
	// 占住第一个历史名，让这次 rename 失败
	if err := os.Mkdir(filepath.Join(logDir, today+"-0000001.log"), 0o755); err != nil {
		t.Fatalf("mkdir conflict: %v", err)
	}

	if _, err := rot.Write(payload); err == nil || !strings.Contains(err.Error(), "滚动日志 rename 失败") {
		t.Fatalf("want rename error, got %v", err)
	}

	recovered := []byte(strings.Repeat("y", 40) + "\n")
	if _, err := rot.Write(recovered); err != nil {
		t.Fatalf("write after rename failure: %v", err)
	}
	if err := rot.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}

	history := filepath.Join(logDir, today+"-0000002.log")
	gotHistory, err := os.ReadFile(history)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if string(gotHistory) != string(payload) {
		t.Fatalf("history = %q, want first payload", gotHistory)
	}
	gotActive, err := os.ReadFile(filepath.Join(logDir, "info.log"))
	if err != nil {
		t.Fatalf("read active: %v", err)
	}
	if string(gotActive) != string(recovered) {
		t.Fatalf("active = %q, want recovered payload", gotActive)
	}

	if err := rot.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := rot.Write(payload); err == nil || !strings.Contains(err.Error(), "日志文件已关闭") {
		t.Fatalf("closed write = %v, want 日志文件已关闭", err)
	}
}

// TestFileRotator_DefaultUsesProcessTimezone 验证未指定时区时跟随进程时区
func TestFileRotator_DefaultUsesProcessTimezone(t *testing.T) {
	loc := time.Local

	rot, err := NewFileRotator(RotatorOptions{
		RootDir:       t.TempDir(),
		LogType:       "info",
		MaxSizeMB:     1,
		RetentionDays: 1,
		MaxBackups:    1,
		MaxTotalMB:    1,
	})
	if err != nil {
		t.Fatalf("NewFileRotator: %v", err)
	}
	defer func() { _ = rot.Close() }()

	if rot.location != loc {
		t.Fatalf("location = %v, want process time.Local", rot.location)
	}
}

// names 提取目录项名称列表
func names(entries []os.DirEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// assertFileContains 断言文件包含指定内容
func assertFileContains(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !strings.Contains(string(b), want) {
		t.Fatalf("%s missing %q, content=%s", path, want, string(b))
	}
}

// assertFileNotContains 断言文件不包含指定内容
func assertFileNotContains(t *testing.T, path, ban string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if strings.Contains(string(b), ban) {
		t.Fatalf("%s should not contain %q, content=%s", path, ban, string(b))
	}
}

// assertJSONField 断言日志首行 JSON 指定字段值
func assertJSONField(t *testing.T, path, key, want string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		t.Fatalf("empty file %s", path)
	}
	var m map[string]any
	if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
		t.Fatalf("json %s: %v body=%s", path, err, sc.Text())
	}
	got, _ := m[key].(string)
	if got != want {
		t.Fatalf("%s field %s=%q want %q full=%v", path, key, got, want, m)
	}
}

func TestLoggerAPIAndEncoderEdges(t *testing.T) {
	prev := defaultHub.Load()
	t.Cleanup(func() { defaultHub.Store(prev) })
	defaultHub.Store(nil)

	Debug(context.Background(), "debug")
	DebugWithoutCtx("debug")
	InfoWithoutCtx("info", 7, "n")
	WarnWithoutCtx("warn", "only-key")
	ErrorWithoutCtx("error")
	Access(context.Background(), "access")
	write(context.Background(), zapcore.DPanicLevel, "unexpected")
	if dropTraceparent(nil) != nil || keepCallerTraceparent(nil) != nil || kvToFields() != nil {
		t.Fatal("空字段应返回 nil")
	}
	if accessLogger(context.Background()) == nil || infoLogger(context.Background()) == nil || errorLogger(context.Background()) == nil || debugLogger(context.Background()) == nil || fallbackLogger() == nil {
		t.Fatal("未初始化时应回退到开发日志")
	}
	if Flush(0) != nil || Sync() != nil {
		t.Fatal("未初始化时刷新应为空操作")
	}
	_ = CurrentAccessConfig()
	if MaskQuery("a=1") != "a=1" {
		t.Fatal("未初始化时查询串应原样返回")
	}

	enc := newTracingConsoleEncoder(zap.NewDevelopmentEncoderConfig()).(*tracingConsoleEncoder)
	if err := enc.AddArray("arr", logArray{}); err != nil {
		t.Fatal(err)
	}
	if err := enc.AddObject("obj", logObject{}); err != nil {
		t.Fatal(err)
	}
	enc.AddBinary("bin", []byte{1})
	enc.AddByteString("bs", []byte("b"))
	enc.AddBool("ok", true)
	enc.AddComplex128("c128", 1+2i)
	enc.AddComplex64("c64", 1+2i)
	enc.AddDuration("d", time.Second)
	enc.AddFloat64("f64", 1.5)
	enc.AddFloat32("f32", 1.5)
	enc.AddInt("i", 1)
	enc.AddInt64("i64", 1)
	enc.AddInt32("i32", 1)
	enc.AddInt16("i16", 1)
	enc.AddInt8("i8", 1)
	enc.AddString("s", "v")
	enc.AddTime("t", time.Unix(0, 0))
	enc.AddUint("u", 1)
	enc.AddUint64("u64", 1)
	enc.AddUint32("u32", 1)
	enc.AddUint16("u16", 1)
	enc.AddUint8("u8", 1)
	enc.AddUintptr("p", 1)
	if err := enc.AddReflected("r", map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	enc.OpenNamespace("ns")
	cloned := enc.Clone()
	buf, err := cloned.EncodeEntry(zapcore.Entry{Message: "m", Time: time.Now()}, []zapcore.Field{zap.String("k", "v")})
	if err != nil {
		t.Fatal(err)
	}
	buf.Free()

	arr := &stringArrayEncoder{}
	arr.AppendBool(true)
	arr.AppendByteString([]byte("x"))
	arr.AppendComplex128(0)
	arr.AppendComplex64(0)
	arr.AppendFloat64(0)
	arr.AppendFloat32(0)
	arr.AppendInt(0)
	arr.AppendInt64(0)
	arr.AppendInt32(0)
	arr.AppendInt16(0)
	arr.AppendInt8(0)
	arr.AppendString("s")
	arr.AppendUint(0)
	arr.AppendUint64(0)
	arr.AppendUint32(0)
	arr.AppendUint16(0)
	arr.AppendUint8(0)
	arr.AppendUintptr(0)
	if arr.String() == "" {
		t.Fatal("字符串编码器应保留追加的文本")
	}

	colorTimeEncoder(time.Now(), &stringArrayEncoder{})
	colorCallerEncoder(zapcore.EntryCaller{}, &stringArrayEncoder{})
	colorNameEncoder("", &stringArrayEncoder{})
	colorNameEncoder("logger", &stringArrayEncoder{})
	for _, level := range []string{"debug", "info", "warn", "warning", "error", "nope"} {
		_ = parseLevel(level, zapcore.InfoLevel)
	}
	if ignoreSyncError(nil) != nil {
		t.Fatal("nil 同步错误应忽略")
	}
	if ignoreSyncError(&os.PathError{Op: "sync", Path: "stdout", Err: errors.New("bad")}) != nil {
		t.Fatal("stdout 同步错误应忽略")
	}
	if ignoreSyncError(errors.New("disk")) == nil {
		t.Fatal("普通同步错误应保留")
	}
	if _, err := (&colorConsoleWriter{w: failWriter{}}).Write([]byte("x")); err == nil {
		t.Fatal("控制台写入失败应返回错误")
	}
	if _, err := (&colorConsoleWriter{w: &bytes.Buffer{}}).Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
}
