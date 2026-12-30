package config

import (
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"gopkg.in/yaml.v3"

	"github.com/hwwadmin/yomi-boot/errs"
)

// LoadConfig 按注册表加载配置：严格根 key → Bind → Validate
func LoadConfig(configPath string, reg *Registry) (*Config, error) {
	if reg == nil {
		return nil, errs.New("配置注册表不能为空")
	}

	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, errs.Wrap(err, "加载配置文件失败")
	}
	values, err := parseYAML(string(raw))
	if err != nil {
		return nil, errs.Wrap(err, "解析配置文件失败")
	}
	root, err := normalizeRoot(values)
	if err != nil {
		return nil, err
	}
	if unknown := unknownRootKeys(root, reg); len(unknown) > 0 {
		return nil, errs.New(formatUnknownRootKeys(unknown))
	}

	// 每次从注册时的默认值重新绑定。即使某段解析失败，也不影响已有配置。
	reg.loadMu.Lock()
	defer reg.loadMu.Unlock()
	cfg := &Config{sections: make(map[string]any, len(reg.sections)), order: reg.Keys(), supplied: make(map[string]bool, len(root))}
	for key, value := range root {
		cfg.indexSetting(key, value)
	}
	for i, s := range reg.sections {
		key := sectionKey(s.Key())
		target := cloneSetting(reg.defaults[i]).Interface()
		if err := Decode(root[key], target); err != nil {
			if field, ok := errs.AsType[*mapstructure.DecodeError](err); ok && field.Name() != "" {
				return nil, errs.Wrap(err, "解析配置字段失败: %s.%s", key, field.Name())
			}
			return nil, errs.Wrap(err, "解析配置段失败: %s", s.Key())
		}
		cfg.sections[key] = target
	}

	for _, s := range reg.sections {
		if err := validateSection(s, cfg); err != nil {
			return nil, err
		}
	}
	// 全部校验通过才更新注册目标，保持返回的快照与注册目标相互独立。
	for _, s := range reg.sections {
		dst := reflect.ValueOf(s.Target()).Elem()
		dst.Set(cloneSetting(reflect.ValueOf(cfg.sections[sectionKey(s.Key())])).Elem())
	}
	return cfg, nil
}

func (c *Config) indexSetting(path string, value any) {
	c.supplied[path], _ = switchValue(value)
	if fields, ok := value.(map[string]any); ok {
		for key, v := range fields {
			c.indexSetting(path+"."+sectionKey(key), v)
		}
	}
}

// Decode 将已解析的配置绑定到目标结构体，嵌套扩展配置与根配置使用同样的字段和布尔值检查。
func Decode(value, target any) error {
	if value == nil {
		return nil
	}
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:           target,
		ErrorUnused:      true,
		WeaklyTypedInput: true,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			decodeBool,
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.StringToSliceHookFunc(","),
		),
	})
	if err != nil {
		return err
	}
	return decoder.Decode(value)
}

func decodeBool(_, to reflect.Kind, value any) (any, error) {
	if to != reflect.Bool {
		return value, nil
	}
	if enabled, ok := switchValue(value); ok {
		return enabled, nil
	}
	return nil, errs.New("布尔配置只能为 true 或 false")
}

// switchValue 是显式开关检查和类型化配置绑定共用的布尔语法。
func switchValue(value any) (bool, bool) {
	switch v := value.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(v) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

// validateSection 优先在本次加载的副本上校验。手工实现的 Section 可能直接读取
// 自己的 Target，因此在其 Validate 期间临时绑定，出错或 panic 时同样恢复原值。
func validateSection(s Section, cfg *Config) error {
	defer func() {
		if v := recover(); v != nil {
			cause, ok := v.(error)
			if !ok {
				cause = fmt.Errorf("%v", v)
			}
			panic(fmt.Errorf("validate section %s: %w", s.Key(), cause))
		}
	}()
	if v, ok := s.(interface{ validateCandidate(*Config) error }); ok {
		return v.validateCandidate(cfg)
	}
	target := reflect.ValueOf(s.Target())
	value := target.Elem()
	previous := reflect.New(value.Type()).Elem()
	previous.Set(value)
	key := sectionKey(s.Key())
	candidate := reflect.ValueOf(cfg.sections[key])
	value.Set(candidate.Elem())
	cfg.sections[key] = target.Interface()
	defer func() {
		candidate.Elem().Set(value)
		cfg.sections[key] = candidate.Interface()
		value.Set(previous)
	}()
	return s.Validate(cfg)
}

// decodeSingleYAML 显式读到流结尾。yaml.Unmarshal 对第二个文档不报错，
// 这里统一拒绝多文档输入。
func decodeSingleYAML(content string, target any) error {
	decoder := yaml.NewDecoder(strings.NewReader(content))
	if err := decoder.Decode(target); err != nil {
		if err == io.EOF {
			return nil
		}
		return err
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return errs.New("配置文件只能包含一个 YAML 文档")
	}
	return nil
}

func normalizeRoot(values map[string]any) (map[string]any, error) {
	root := make(map[string]any, len(values))
	for k, v := range values {
		if strings.TrimSpace(k) != k {
			return nil, errs.Newf("配置根 key 不能包含首尾空白: %q", k)
		}
		key := sectionKey(k)
		if _, found := root[key]; found {
			return nil, errs.Newf("配置根 key 重复: %s", k)
		}
		root[key] = v
	}
	return root, nil
}

// unknownRootKeys 返回 YAML 中未注册的根 key（排序后便于稳定报错）
func unknownRootKeys(rootKeys map[string]any, reg *Registry) []string {
	var unknown []string
	for key := range rootKeys {
		if !reg.Has(key) {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	return unknown
}
