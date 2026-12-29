// Package config_test 配置注册与加载单测（外部测试包，避免与能力包 import cycle）
//
// @author zwei
package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/core/config"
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

const (
	testAppSectionKey       = "app"
	testHTTPSectionKey      = "http"
	testSnowflakeSectionKey = "snowflake"
)

// testRegistry 返回配置加载单测用注册表
func testRegistry() *config.Registry {
	return config.NewRegistry().Register(
		config.NewSection(testAppSectionKey, &testAppConfig{}, nil),
		config.NewSection(testHTTPSectionKey, &testHTTPConfig{}, nil),
		config.NewSection(testSnowflakeSectionKey, &testSnowflakeConfig{}, nil),
	)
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
	_, err := config.LoadConfig(path, testRegistry())
	if err == nil {
		t.Fatal("期望未注册根 key 失败")
	}
	if !strings.Contains(err.Error(), "配置存在未注册段") || !strings.Contains(err.Error(), "unknown_biz") {
		t.Fatalf("错误信息不符合严格策略: %v", err)
	}
}

// TestLoadConfig_OK 验证合法 YAML 加载与 MustSection 取值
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
	cfg, err := config.LoadConfig(path, testRegistry())
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	app := config.MustSection[testAppConfig](cfg, testAppSectionKey)
	if app.Name != "demo" {
		t.Fatalf("app.name=%q", app.Name)
	}
	httpCfg := config.MustSection[testHTTPConfig](cfg, testHTTPSectionKey)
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
		Flag bool `mapstructure:"flag"`
	}
	const bizSectionKey = "biz"
	biz := &bizConfig{}
	reg := testRegistry().Register(config.NewSection(bizSectionKey, biz, nil))
	cfg, err := config.LoadConfig(path, reg)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	got := config.MustSection[bizConfig](cfg, bizSectionKey)
	if !got.Flag {
		t.Fatal("期望 biz.flag=true")
	}
}

// TestLoadConfig_EmptyRegistry 验证空注册表可加载空配置（PluginSet 零配置段场景）
func TestLoadConfig_EmptyRegistry(t *testing.T) {
	path := writeTempYAML(t, "{}\n")

	cfg, err := config.LoadConfig(path, config.NewRegistry())
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if got := len(cfg.Keys()); got != 0 {
		t.Fatalf("配置段数量 = %d, want 0", got)
	}
}

// TestRegistry_DuplicateKeyPanics 验证重复 key 注册 panic
func TestRegistry_DuplicateKeyPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("期望重复 key panic")
		}
	}()
	testRegistry().Register(config.NewSection(testAppSectionKey, &testAppConfig{}, nil))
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

func TestRegistryNilAndEmptyKey(t *testing.T) {
	var reg *config.Registry
	if reg.Has("app") || reg.Keys() != nil {
		t.Fatal("nil 注册表应为空")
	}
	expectPanic(t, func() { reg.Register() })

	reg = &config.Registry{}
	target := &testAppConfig{}
	reg.Register(config.NewSection("app", target, nil))
	if !reg.Has(" app ") || len(reg.Keys()) != 1 {
		t.Fatalf("keys=%v has=%v", reg.Keys(), reg.Has("app"))
	}
	expectPanic(t, func() { reg.Register(nil) })
	expectPanic(t, func() { config.NewSection[testAppConfig]("empty", nil, nil) })
	expectPanic(t, func() {
		reg.Register(config.NewSection("   ", &testAppConfig{}, nil))
	})
}

func TestConfigAccessorsAndMustSection(t *testing.T) {
	var cfg *config.Config
	if cfg.Has("app") || cfg.Keys() != nil {
		t.Fatal("nil 配置应为空")
	}
	expectPanic(t, func() { config.MustSection[testAppConfig](cfg, "app") })

	path := writeTempYAML(t, "app:\n  name: demo\n")
	loaded, err := config.LoadConfig(path, config.NewRegistry().Register(
		config.NewSection(testAppSectionKey, &testAppConfig{}, nil),
	))
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if !loaded.Has(" app ") || len(loaded.Keys()) != 1 {
		t.Fatalf("keys=%v", loaded.Keys())
	}
	expectPanic(t, func() { config.MustSection[testAppConfig](loaded, "missing") })
	expectPanic(t, func() { config.MustSection[testHTTPConfig](loaded, testAppSectionKey) })
}

func TestLoadConfig_FailureEdges(t *testing.T) {
	if _, err := config.LoadConfig("missing.yml", nil); err == nil {
		t.Fatal("空注册表应失败")
	}
	missing := filepath.Join(t.TempDir(), "missing.yml")
	if _, err := config.LoadConfig(missing, config.NewRegistry()); err == nil {
		t.Fatal("缺少文件应失败")
	}
	bad := writeTempYAML(t, ":\n  - [")
	if _, err := config.LoadConfig(bad, config.NewRegistry()); err == nil {
		t.Fatal("非法 YAML 应失败")
	}
	path := writeTempYAML(t, "app:\n  name: demo\n")
	reg := config.NewRegistry().Register(config.NewSection(testAppSectionKey, &testAppConfig{}, func(*testAppConfig, *config.Config) error {
		return errors.New("bad section")
	}))
	if _, err := config.LoadConfig(path, reg); err == nil {
		t.Fatal("校验失败应返回错误")
	}

	expectPanic(t, func() { config.MustLoadConfig(missing, config.NewRegistry()) })
}

func TestExpandEnvDefaults_StopsAfterNewline(t *testing.T) {
	t.Setenv("YOMI_NEWLINE", "a\nb")
	if _, err := config.ExpandEnvDefaults("${YOMI_NEWLINE} ${YOMI_OTHER:ok}"); err == nil {
		t.Fatal("替换值含换行应失败")
	}
	_ = os.Unsetenv("YOMI_NEWLINE")
}

func TestSectionNamesUseViperCaseRules(t *testing.T) {
	dest := &testHTTPConfig{Port: 1}
	reg := config.NewRegistry().Register(config.NewSection("Jobs", dest, nil))
	expectPanic(t, func() { reg.Register(config.NewSection("jobs", &testHTTPConfig{}, nil)) })
	cfg, err := config.LoadConfig(writeTempYAML(t, "JOBS:\n  port: 30\n"), reg)
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Has("jobs") || !cfg.Has("JoBs") || cfg.Keys()[0] != "Jobs" || config.MustSection[testHTTPConfig](cfg, "jobs").Port != 30 {
		t.Fatalf("注册、加载和查找的段名不一致: keys=%v target=%+v", cfg.Keys(), dest)
	}
	_, err = config.LoadConfig(writeTempYAML(t, "jobs: {port: 10}\nJobs: {port: 20}\n"), reg)
	if err == nil || !strings.Contains(err.Error(), "重复") || dest.Port != 30 {
		t.Fatalf("大小写冲突不能覆盖上一次成功配置: err=%v port=%d", err, dest.Port)
	}
}

func TestLoadConfigRejectsDiscardedInputWithoutChangingActiveConfig(t *testing.T) {
	t.Setenv("YOMI_TEST_PORT", "9090")
	target := &testHTTPConfig{Port: 80}
	reg := config.NewRegistry().Register(config.NewSection("http", target, nil))
	if _, err := config.LoadConfig(writeTempYAML(t, "---\nhttp: {port: 8080}\n...\n"), reg); err != nil || target.Port != 8080 {
		t.Fatalf("单文档加载失败: %+v %v", target, err)
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"multiple", "http: {port: 9000}\n---\nunknown: {}\n", "一个 YAML 文档"},
		{"multiple-with-env", "http: {port: ${YOMI_TEST_PORT}}\n---\nhttp: {port: 9001}\n", "一个 YAML 文档"},
		{"padded", "' http ': {port: 9090}\n", "首尾空白"},
		{"padded-with-env", "'http ': {port: ${YOMI_TEST_PORT}}\n", "首尾空白"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.LoadConfig(writeTempYAML(t, tc.raw), reg)
			if err == nil || !strings.Contains(err.Error(), tc.want) || cfg != nil || target.Port != 8080 {
				t.Fatalf("应拒绝输入且不改变已有配置: cfg=%v port=%d err=%v", cfg, target.Port, err)
			}
		})
	}
}

func TestExplicitSwitchesSurviveScopedCopies(t *testing.T) {
	type flags struct {
		Enabled   bool `mapstructure:"enabled"`
		Consumer  bool `mapstructure:"consumer"`
		DefaultOn bool `mapstructure:"default_on"`
	}
	file := writeTempYAML(t, "demo: {enabled: true, consumer: false}\n")
	cfg, err := config.LoadConfig(file, config.NewRegistry().Register(config.NewSection("demo", &flags{DefaultOn: true}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*config.Config{cfg, cfg.Clone(), cfg.CloneSections("DEMO")} {
		if !c.ExplicitlyEnabled("Demo.Enabled") || !c.Supplied("demo.consumer") || c.ExplicitlyEnabled("demo.consumer") || c.ExplicitlyEnabled("demo.default_on") || !config.MustSection[flags](c, "demo").DefaultOn {
			t.Fatal("explicit true, explicit false and defaults must stay distinct")
		}
	}
	if cfg.CloneSections().ExplicitlyEnabled("demo.enabled") {
		t.Fatal("unexpected switch outside scope")
	}
}

func TestStrictBoolSettings(t *testing.T) {
	type options struct {
		Enabled bool  `mapstructure:"enabled"`
		Capture *bool `mapstructure:"capture"`
	}
	type section struct {
		Flags options `mapstructure:"flags"`
	}
	load := func(t *testing.T, body string) (options, error) {
		t.Helper()
		var target section
		path := writeTempYAML(t, "demo: {flags: {"+body+"}}\n")
		_, err := config.LoadConfig(path, config.NewRegistry().Register(config.NewSection("demo", &target, nil)))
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
	flags, err := load(t, "enabled: false, capture: null")
	if err != nil || flags.Enabled || flags.Capture != nil {
		t.Fatal(flags, err)
	}
}

func TestExplicitSwitchMatchesBoundBool(t *testing.T) {
	type flags struct {
		Enabled *bool `mapstructure:"enabled"`
		Count   int   `mapstructure:"count"`
	}
	type section struct {
		Flags flags `mapstructure:"flags"`
	}
	t.Setenv("YOMI_FLAG", "tRuE")
	for _, value := range []string{"true", "'TrUe'", "'${YOMI_FLAG:false}'", "'fAlSe'", "false", "null"} {
		t.Run(value, func(t *testing.T) {
			path := writeTempYAML(t, "demo: {flags: {enabled: "+value+", count: 1}}")
			cfg, err := config.LoadConfig(path, config.NewRegistry().Register(config.NewSection("demo", &section{}, nil)))
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range []*config.Config{cfg, cfg.Clone(), cfg.CloneSections("demo")} {
				flag := config.MustSection[section](c, "demo").Flags.Enabled
				if !c.Supplied("demo.flags.enabled") || c.ExplicitlyEnabled("demo.flags.enabled") != (flag != nil && *flag) || c.ExplicitlyEnabled("demo.flags.count") {
					t.Fatalf("explicit switch differs from binding for %s", value)
				}
			}
		})
	}
}
