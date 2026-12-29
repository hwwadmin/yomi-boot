package config

import (
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/errors"

	"gopkg.in/yaml.v3"
)

// envDefaultPattern 匹配 ${变量名:默认值} 格式的环境变量占位符
var envDefaultPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::([^}]*))?\}`)

// ExpandEnvDefaults 将 ${VAR:default} 占位符替换为环境变量值；未设置时使用 default。
// 环境变量已设置但为空字符串时，用空字符串，不用 default。
// 替换值含换行时返回错误，不把这段文字拼进待解析的 YAML。
func ExpandEnvDefaults(content string) (string, error) {
	var expandErr error
	expanded := envDefaultPattern.ReplaceAllStringFunc(content, func(match string) string {
		if expandErr != nil {
			return match
		}
		parts := envDefaultPattern.FindStringSubmatch(match)
		name := parts[1]
		value := ""
		if found, ok := os.LookupEnv(name); ok {
			value = found
		} else if len(parts) >= 3 {
			value = parts[2]
		}
		if strings.ContainsAny(value, "\r\n") {
			expandErr = errors.Newf("配置占位符 ${%s} 的替换值含有换行，拒绝展开", name)
			return match
		}
		return value
	})
	if expandErr != nil {
		return "", expandErr
	}
	return expanded, nil
}

// expandYAMLScalars 在 YAML 识别出标量之后替换占位符，防止替换值被识别为注释、
// 八进制数或布尔值。整数、布尔、时长等目标字段仍由 UnmarshalKey 按类型转换。
func expandYAMLScalars(raw string) (string, error) {
	if !envDefaultPattern.MatchString(raw) {
		return raw, nil
	}

	// 先用普通字符串遮住占位符，兼容行内集合和含 YAML 特殊字符的默认值。
	prefix := "__YOMI_ENV_"
	for strings.Contains(raw, prefix) {
		prefix += "_"
	}
	var replacements []string
	var err error
	masked := envDefaultPattern.ReplaceAllStringFunc(raw, func(match string) string {
		if err != nil {
			return ""
		}
		var value string
		value, err = ExpandEnvDefaults(match)
		token := prefix + strconv.Itoa(len(replacements)/2) + "__"
		replacements = append(replacements, token, value)
		return token
	})
	if err != nil {
		return "", err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(masked), &doc); err != nil {
		return "", err
	}
	replacer := strings.NewReplacer(replacements...)
	var expand func(*yaml.Node)
	expand = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode && strings.Contains(n.Value, prefix) {
			n.Value = replacer.Replace(n.Value)
			if n.Tag == "!!str" {
				n.Style = yaml.DoubleQuotedStyle
			}
		}
		for _, child := range n.Content {
			expand(child)
		}
	}
	expand(&doc)
	expanded, err := yaml.Marshal(&doc)
	return string(expanded), err
}
