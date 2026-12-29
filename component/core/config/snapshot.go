package config

import (
	"reflect"
	"strings"
)

// Clone 为各插件提供独立的配置树，避免选择阶段的修改影响其他节点。
func (c *Config) Clone() *Config {
	out := &Config{supplied: c.supplied, order: c.Keys(), sections: make(map[string]any, len(c.sections))}
	for k, v := range c.sections {
		out.sections[k] = cloneSetting(reflect.ValueOf(v)).Interface()
	}
	return out
}

// cloneSetting 复制 YAML 配置树中的可写字段，避免解码器重用上次的指针、容器和默认值。
// time.Time 等含私有字段的值类型先整体复制，私有字段不参与配置绑定。
func cloneSetting(v reflect.Value) reflect.Value {
	return copySetting(v, make(map[settingRef]reflect.Value))
}

// 保留默认值中的共享引用，防止循环指针造成无限递归。
type settingRef struct {
	typ    reflect.Type
	ptr    uintptr
	length int
}

func copySetting(v reflect.Value, seen map[settingRef]reflect.Value) reflect.Value {
	var ref settingRef
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		ref = settingRef{typ: v.Type(), ptr: v.Pointer()}
		if v.Kind() == reflect.Slice {
			ref.length = v.Len()
		}
		if out, ok := seen[ref]; ok {
			return out
		}
	}
	switch v.Kind() {
	case reflect.Pointer:
		out := reflect.New(v.Type().Elem())
		seen[ref] = out
		out.Elem().Set(copySetting(v.Elem(), seen))
		return out
	case reflect.Interface:
		out := reflect.New(v.Type()).Elem()
		out.Set(copySetting(v.Elem(), seen))
		return out
	case reflect.Map:
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		seen[ref] = out
		it := v.MapRange()
		for it.Next() {
			out.SetMapIndex(it.Key(), copySetting(it.Value(), seen))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if out.Field(i).CanSet() {
				out.Field(i).Set(copySetting(v.Field(i), seen))
			}
		}
		return out
	case reflect.Slice, reflect.Array:
		var out reflect.Value
		if v.Kind() == reflect.Slice {
			out = reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			seen[ref] = out
		} else {
			out = reflect.New(v.Type()).Elem()
		}
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(copySetting(v.Index(i), seen))
		}
		return out
	default:
		return v
	}
}

// CloneSections 只复制请求的配置段和显式键。保留注册顺序，未注册的段保持缺席。
func (c *Config) CloneSections(names ...string) *Config {
	out := &Config{sections: make(map[string]any, len(names)), supplied: make(map[string]bool)}
	for _, name := range names {
		key := sectionKey(name)
		if c.Has(key) && !out.Has(key) {
			out.sections[key] = cloneSetting(reflect.ValueOf(c.sections[key])).Interface()
		}
	}
	for _, name := range c.order {
		if out.Has(name) {
			out.order = append(out.order, name)
		}
	}
	for key, enabled := range c.supplied {
		root, _, _ := strings.Cut(key, ".")
		if out.Has(root) {
			out.supplied[key] = enabled
		}
	}
	return out
}
