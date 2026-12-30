package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/config"
)

// testAppConfig 测试用 app 配置段
type testAppConfig struct {
	Name string `mapstructure:"name"`
}

// testHTTPConfig 测试用 http 配置段
type testHTTPConfig struct {
	Port         int    `mapstructure:"port"`
	RouterPrefix string `mapstructure:"router_prefix"`
}

// testSnowflakeConfig 测试用 snowflake 配置段
type testSnowflakeConfig struct {
	WorkerID *int `mapstructure:"worker_id"`
}

func (testAppConfig) Validate() error       { return nil }
func (testHTTPConfig) Validate() error      { return nil }
func (testSnowflakeConfig) Validate() error { return nil }

type validSettings struct{}

func (validSettings) Validate() error { return nil }

func testSections() []config.Section {
	return []config.Section{
		config.Bind("app", &testAppConfig{}),
		config.Bind("http", &testHTTPConfig{}),
		config.Bind("snowflake", &testSnowflakeConfig{}),
	}
}

// TestLoadConfig_StrictUnknownRootKey 验证未注册根 key 时加载失败
func TestLoadConfig_StrictUnknownRootKey(t *testing.T) {
	path := writeTempYAML(t, `
app:
  name: demo
http:
  port: 8080
snowflake:
  worker_id: 1
unknown_biz:
  foo: 1
`)
	err := config.Load(path, testSections()...)
	if err == nil {
		t.Fatal("期望未注册根 key 失败")
	}
	if !strings.Contains(err.Error(), "配置存在未注册段") || !strings.Contains(err.Error(), "unknown_biz") {
		t.Fatalf("错误信息不符合严格策略: %v", err)
	}
}

// TestLoadConfig_OK 验证直接绑定到应用的强类型字段
func TestLoadConfig_OK(t *testing.T) {
	path := writeTempYAML(t, `
app:
  name: demo
http:
  port: 8080
  router_prefix: /admin/api
snowflake:
  worker_id: 1
`)
	var app testAppConfig
	var httpCfg testHTTPConfig
	var snow testSnowflakeConfig
	if err := config.Load(path, config.Bind("app", &app), config.Bind("http", &httpCfg), config.Bind("snowflake", &snow)); err != nil {
		t.Fatal(err)
	}
	if snow.WorkerID == nil || *snow.WorkerID != 1 {
		t.Fatal(snow.WorkerID)
	}
	if app.Name != "demo" {
		t.Fatalf("app.name=%q", app.Name)
	}
	if httpCfg.Port != 8080 {
		t.Fatalf("http.port=%d", httpCfg.Port)
	}
}

// TestLoadConfig_CustomBizSection 验证自定义业务配置段注册与加载
func TestLoadConfig_CustomBizSection(t *testing.T) {
	path := writeTempYAML(t, `
app:
  name: demo
http:
  port: 8080
snowflake:
  worker_id: 1
biz:
  flag: true
`)
	type bizConfig struct {
		validSettings
		Flag bool `mapstructure:"flag"`
	}
	var biz bizConfig
	sections := append(testSections(), config.Bind("biz", &biz))
	if err := config.Load(path, sections...); err != nil || !biz.Flag {
		t.Fatal(biz, err)
	}
}

func TestLoadNoSections(t *testing.T) {
	if err := config.Load(writeTempYAML(t, "{}")); err != nil {
		t.Fatal(err)
	}
}

// writeTempYAML 写入临时 YAML 配置文件并返回路径
func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写临时配置失败: %v", err)
	}
	return path
}

func TestBoolOrAndResolvePath(t *testing.T) {
	if !config.BoolOr(nil, true) {
		t.Fatal("nil 应返回默认值")
	}
	off := false
	if config.BoolOr(&off, true) {
		t.Fatal("显式 false 不应被默认值覆盖")
	}
	if config.BoolOrDefault(nil) {
		t.Fatal("未配置应默认 false")
	}
	on := true
	if !config.BoolOrDefault(&on) {
		t.Fatal("显式 true 应保留")
	}

	t.Setenv("YOMI_CONFIG", " local ")
	if got := config.ResolvePathFromDir("cfg"); got != filepath.Join("cfg", "local.yml") {
		t.Fatalf("ResolvePathFromDir = %q", got)
	}
	t.Setenv("YOMI_CONFIG", "nope")
	if got := config.ResolvePathFromDir("cfg"); !strings.HasSuffix(got, filepath.Join("cfg", "dev.yml")) && got != filepath.Join("cfg", "dev.yml") {
		t.Fatalf("非法环境应回退 dev，实际 %q", got)
	}
	if config.ResolvePath() == "" {
		t.Fatal("ResolvePath 不应为空")
	}
}

func expectPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("应 panic")
		}
	}()
	fn()
}

func TestInvalidBindings(t *testing.T) {
	expectPanic(t, func() { config.Bind("app", (*testAppConfig)(nil)) })
	expectPanic(t, func() { config.Bind("  ", &testAppConfig{}) })
	path := writeTempYAML(t, "{}")
	app := config.Bind("app", &testAppConfig{})
	for _, invalid := range []config.Section{{}, app, config.Bind(" App ", &testAppConfig{})} {
		if err := config.Load(path, app, invalid); err == nil {
			t.Fatal("expected invalid binding")
		}
	}
}

func TestLoadConfig_FailureEdges(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yml")
	if err := config.Load(missing); err == nil {
		t.Fatal("缺少文件应失败")
	}
	if err := config.Load(writeTempYAML(t, ":\n  - [")); err == nil {
		t.Fatal("非法 YAML 应失败")
	}
}

func TestExpandEnvDefaults_StopsAfterNewline(t *testing.T) {
	t.Setenv("YOMI_NEWLINE", "a\nb")
	if _, err := config.ExpandEnvDefaults("${YOMI_NEWLINE} ${YOMI_OTHER:ok}"); err == nil {
		t.Fatal("替换值含换行应失败")
	}
	_ = os.Unsetenv("YOMI_NEWLINE")
}

func TestSectionNamesIgnoreCase(t *testing.T) {
	dest := &testHTTPConfig{Port: 1}
	binding := config.Bind("Jobs", dest)
	if err := config.Load(writeTempYAML(t, "JOBS:\n  port: 30\n"), binding); err != nil || dest.Port != 30 {
		t.Fatal(dest, err)
	}
	err := config.Load(writeTempYAML(t, "jobs: {port: 10}\nJobs: {port: 20}\n"), binding)
	if err == nil || !strings.Contains(err.Error(), "重复") || dest.Port != 30 {
		t.Fatalf("大小写冲突不能覆盖上一次成功配置: err=%v port=%d", err, dest.Port)
	}
}

func TestLoadConfigRejectsDiscardedInputWithoutChangingActiveConfig(t *testing.T) {
	t.Setenv("YOMI_TEST_PORT", "9090")
	target := &testHTTPConfig{Port: 80}
	binding := config.Bind("http", target)
	if err := config.Load(writeTempYAML(t, "---\nhttp: {port: 8080}\n...\n"), binding); err != nil || target.Port != 8080 {
		t.Fatalf("单文档加载失败: %+v %v", target, err)
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"multiple", "http: {port: 9000}\n---\nunknown: {}\n", "一个 YAML 文档"},
		{"multiple-with-env", "http: {port: ${YOMI_TEST_PORT}}\n---\nhttp: {port: 9001}\n", "一个 YAML 文档"},
		{"padded", "' http ': {port: 9090}\n", "首尾空白"},
		{"padded-with-env", "'http ': {port: ${YOMI_TEST_PORT}}\n", "首尾空白"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := config.Load(writeTempYAML(t, tc.raw), binding)
			if err == nil || !strings.Contains(err.Error(), tc.want) || target.Port != 8080 {
				t.Fatalf("应拒绝输入且不改变已有配置: port=%d err=%v", target.Port, err)
			}
		})
	}
}

func TestBoundFlagsRetainDefaults(t *testing.T) {
	type flags struct {
		validSettings
		Enabled   bool `mapstructure:"enabled"`
		Consumer  bool `mapstructure:"consumer"`
		DefaultOn bool `mapstructure:"default_on"`
	}
	file := writeTempYAML(t, "demo: {enabled: true, consumer: false}\n")
	got := flags{DefaultOn: true}
	if err := config.Load(file, config.Bind("DEMO", &got)); err != nil {
		t.Fatal(err)
	}
	if got != (flags{Enabled: true, DefaultOn: true}) {
		t.Fatalf("unexpected bound flags: %+v", got)
	}
}

func TestStrictBoolSettings(t *testing.T) {
	type options struct {
		Enabled bool  `mapstructure:"enabled"`
		Capture *bool `mapstructure:"capture"`
	}
	type section struct {
		validSettings
		Flags options `mapstructure:"flags"`
	}
	load := func(t *testing.T, body string) (options, error) {
		t.Helper()
		var target section
		path := writeTempYAML(t, "demo: {flags: {"+body+"}}\n")
		err := config.Load(path, config.Bind("demo", &target))
		return target.Flags, err
	}
	for _, input := range []string{"''", "' '", "0", "1", "-1", "2", "0.5", "'1'", "'t'", "yes", "[]", "{}", "'invalid'"} {
		for _, key := range []string{"enabled", "capture"} {
			t.Run(key+"/"+input, func(t *testing.T) {
				_, err := load(t, key+": "+input)
				if err == nil || !strings.Contains(err.Error(), "demo.flags."+key) {
					t.Fatalf("expected path in error, got %v", err)
				}
			})
		}
	}
	t.Setenv("YOMI_FLAG", "")
	if _, err := load(t, "capture: '${YOMI_FLAG:true}'"); err == nil || !strings.Contains(err.Error(), "demo.flags.capture") {
		t.Fatalf("empty env: %v", err)
	}
	t.Setenv("YOMI_FLAG", "TRUE")
	for _, input := range []string{"true", "'true'", "'${YOMI_FLAG:false}'"} {
		flags, err := load(t, "enabled: "+input+", capture: 'false'")
		if err != nil || !flags.Enabled || flags.Capture == nil || *flags.Capture {
			t.Fatalf("%s %+v %v", input, flags, err)
		}
	}
	for _, input := range []string{"'TrUe'", "'fAlSe'"} {
		flags, err := load(t, "capture: "+input)
		if err != nil || flags.Capture == nil || *flags.Capture != (input == "'TrUe'") {
			t.Fatalf("%s %+v %v", input, flags, err)
		}
	}
	flags, err := load(t, "enabled: false, capture: null")
	if err != nil || flags.Enabled || flags.Capture != nil {
		t.Fatal(flags, err)
	}
}
