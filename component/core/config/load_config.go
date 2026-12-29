package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/errors"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// LoadConfig 按注册表加载配置：严格根 key → Bind → Validate
func LoadConfig(configPath string, reg *Registry) (*Config, error) {
	if reg == nil {
		return nil, errors.New("配置注册表不能为空")
	}

	v := viper.New()
	v.SetConfigFile(configPath)
	v.SetConfigType("yml")

	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, errors.Wrap(err, "加载配置文件失败")
	}
	expanded, err := expandYAMLScalars(string(raw))
	if err != nil {
		return nil, errors.Wrap(err, "展开配置占位符失败")
	}

	if err := v.ReadConfig(bytes.NewReader([]byte(expanded))); err != nil {
		return nil, errors.Wrap(err, "加载配置文件失败")
	}

	rootKeys, err := yamlRootKeys(expanded)
	if err != nil {
		return nil, errors.Wrap(err, "解析配置根 key 失败")
	}
	if unknown := unknownRootKeys(rootKeys, reg); len(unknown) > 0 {
		return nil, errors.New(formatUnknownRootKeys(unknown))
	}

	// 每次从注册时的默认值重新绑定。即使某段解析失败，也不影响已有配置。
	reg.loadMu.Lock()
	defer reg.loadMu.Unlock()
	cfg := &Config{sections: make(map[string]any, len(reg.sections)), order: reg.Keys(), supplied: make(map[string]bool, len(rootKeys))}
	for _, key := range rootKeys {
		cfg.supplied[key] = false
	}
	for _, key := range v.AllKeys() {
		// 保留路径的存在性。非开关字段同样可被 Supplied 查询，不能用弱类型转换推断启用状态。
		enabled, _ := switchValue(v.Get(key))
		cfg.supplied[sectionKey(key)] = enabled
	}
	for i, s := range reg.sections {
		key := sectionKey(s.Key())
		target := cloneSetting(reg.defaults[i]).Interface()
		if err := v.UnmarshalKey(key, target, sectionDecoder); err != nil {
			if field, ok := errors.AsType[*mapstructure.DecodeError](err); ok && field.Name() != "" {
				return nil, errors.Wrap(err, "解析配置字段失败: %s.%s", key, field.Name())
			}
			return nil, errors.Wrap(err, "解析配置段失败: %s", s.Key())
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

// 保留 Viper 的时长、切片等默认解码规则，在弱类型转换之前检查开关。
func sectionDecoder(dc *mapstructure.DecoderConfig) {
	dc.ErrorUnused = true
	dc.DecodeHook = mapstructure.ComposeDecodeHookFunc(decodeBool, dc.DecodeHook)
}

func decodeBool(_, to reflect.Kind, value any) (any, error) {
	if to != reflect.Bool {
		return value, nil
	}
	if enabled, ok := switchValue(value); ok {
		return enabled, nil
	}
	return nil, errors.New("布尔配置只能为 true 或 false")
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
// 因此环境变量展开前和根键校验时都需要执行这一检查。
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
		return errors.New("配置文件只能包含一个 YAML 文档")
	}
	return nil
}

// yamlRootKeys 从已展开 YAML 文本提取根层 key
func yamlRootKeys(expanded string) ([]string, error) {
	var root map[string]any
	if err := decodeSingleYAML(expanded, &root); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(root))
	seen := make(map[string]string, len(root))
	for k := range root {
		if strings.TrimSpace(k) != k {
			return nil, errors.Newf("配置根 key 不能包含首尾空白: %q", k)
		}
		key := sectionKey(k)
		if other, found := seen[key]; found {
			return nil, errors.Newf("配置根 key 重复: %s 与 %s", other, k)
		}
		seen[key] = k
		keys = append(keys, k)
	}
	return keys, nil
}

// unknownRootKeys 返回 YAML 中未注册的根 key（排序后便于稳定报错）
func unknownRootKeys(rootKeys []string, reg *Registry) []string {
	var unknown []string
	for _, key := range rootKeys {
		if !reg.Has(key) {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	return unknown
}
