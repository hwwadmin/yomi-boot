package config

import (
	"io"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"gopkg.in/yaml.v3"

	"github.com/hwwadmin/yomi-boot/errs"
)

// Section 将一个 YAML 根字段绑定到具体的配置变量。
type Section struct {
	key     string
	prepare func(any) (commit func(), err error)
}

// Bind 保存初始默认值。重复加载同一组绑定时，省略的字段会恢复默认值。
func Bind[T any, P interface {
	*T
	Validate() error
}](key string, dst P) Section {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" || dst == nil {
		panic("config.Bind: empty key or nil target")
	}
	defaults := cloneSetting(dst)
	return Section{key: key, prepare: func(value any) (func(), error) {
		var next P = cloneSetting(defaults)
		if err := Decode(value, next); err != nil {
			if field, ok := errs.AsType[*mapstructure.DecodeError](err); ok && field.Name() != "" {
				return nil, errs.Wrap(err, "解析配置字段失败: %s.%s", key, field.Name())
			}
			return nil, errs.Wrap(err, "解析配置段失败: %s", key)
		}
		if err := next.Validate(); err != nil {
			return nil, errs.Wrap(err, "校验配置段失败: %s", key)
		}
		return func() { *dst = *next }, nil
	}}
}

// Load 先解码并校验全部配置，成功后才更新调用方的变量。并发加载请使用独立目标。
func Load(path string, sections ...Section) error {
	if path == "" {
		path = ResolvePath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return errs.Wrap(err, "加载配置文件失败")
	}
	values, err := parseYAML(string(raw))
	if err != nil {
		return errs.Wrap(err, "解析配置文件失败")
	}
	root, err := normalizeRoot(values)
	if err != nil {
		return err
	}

	keys := make(map[string]bool, len(sections))
	for _, s := range sections {
		if s.key == "" || keys[s.key] {
			return errs.Newf("配置段为空或重复: %q", s.key)
		}
		keys[s.key] = true
	}
	var unknown []string
	for key := range root {
		if !keys[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) != 0 {
		sort.Strings(unknown)
		return errs.Newf("配置存在未注册段: %s", strings.Join(unknown, ", "))
	}

	commits := make([]func(), 0, len(sections))
	for _, s := range sections {
		commit, err := s.prepare(root[s.key])
		if err != nil {
			return err
		}
		commits = append(commits, commit)
	}
	for _, commit := range commits {
		commit()
	}
	return nil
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
	switch v := value.(type) {
	case bool:
		return v, nil
	case string:
		switch strings.ToLower(v) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}
	return nil, errs.New("布尔配置只能为 true 或 false")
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
		key := strings.ToLower(k)
		if _, found := root[key]; found {
			return nil, errs.Newf("配置根 key 重复: %s", k)
		}
		root[key] = v
	}
	return root, nil
}
