package config

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestFailedReloadPreservesLastGoodConfig(t *testing.T) {
	type sample struct {
		Name  string
		Batch int
	}
	file := filepath.Join(t.TempDir(), "unit.yml")
	dest := &sample{}
	reg := NewRegistry().Register(NewSection("worker", dest, func(s *sample, cfg *Config) error {
		if dest == s || dest.Batch < 0 || s != MustSection[sample](cfg, "worker") {
			t.Fatal("校验前不应覆盖已生效的配置")
		}
		if s.Batch < 0 {
			return errors.New("bad batch")
		}
		return nil
	}))
	put := func(body string) {
		if e := os.WriteFile(file, []byte(body), 0o600); e != nil {
			t.Fatal(e)
		}
	}
	put("worker:\n  name: first\n  batch: 10\n")
	first, e := LoadConfig(file, reg)
	if e != nil {
		t.Fatal(e)
	}
	put("worker:\n  name: second\n  batch: -1\n")
	_, e = LoadConfig(file, reg)
	v := *MustSection[sample](first, "worker")
	t.Logf("failed reload err=%v, previously valid instance now=%+v", e, v)
	if e == nil || v.Batch != 10 {
		t.Error("invalid reload mutated previous config")
	}
	put("worker:\n  name: third\n")
	_, e = LoadConfig(file, reg)
	t.Logf("reloading file without batch: err=%v", e)
	if e != nil {
		t.Error("value from failed load retained")
	}
}

func TestReloadIsolatesNestedSettings(t *testing.T) {
	type example struct {
		Limit *int
		Tags  []string
		Names map[string]string
	}
	n := 7
	dest := example{Limit: &n, Tags: []string{"initial"}, Names: map[string]string{"key": "default"}}
	reg := NewRegistry().Register(NewSection("options", &dest, func(v *example, _ *Config) error {
		if *v.Limit < 0 {
			return errors.New("negative limit")
		}
		return nil
	}))
	path := filepath.Join(t.TempDir(), "config.yml")
	load := func(body string) (*Config, error) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(path, reg)
	}
	a, err := load("options: {limit: 10, tags: [first], names: {key: one}}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = load("options: {limit: -2, tags: [bad], names: {key: bad}}"); err == nil {
		t.Fatal("应拒绝错误配置")
	}
	if *dest.Limit != 10 || dest.Tags[0] != "first" || dest.Names["key"] != "one" {
		t.Fatalf("目标未回滚: %+v", dest)
	}
	b, err := load("{}")
	if err != nil {
		t.Fatal(err)
	}
	now, old := MustSection[example](b, "options"), MustSection[example](a, "options")
	if *now.Limit != 7 || now.Tags[0] != "initial" || now.Names["key"] != "default" {
		t.Fatalf("未恢复注册时默认值: %+v", now)
	}
	if *old.Limit != 10 || old.Tags[0] != "first" || old.Names["key"] != "one" {
		t.Fatalf("旧快照被修改: %+v", old)
	}
}

func TestReloadConcurrentSnapshots(t *testing.T) {
	type options struct{ Names []string }
	reg := NewRegistry().Register(NewSection("options", &options{}, nil))
	dir := t.TempDir()
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		file := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(file, []byte("options: {names: ["+name+"]}"), 0o600); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for range 5 {
				cfg, err := LoadConfig(file, reg)
				if err != nil {
					t.Error(err)
					return
				}
				if got := MustSection[options](cfg, "options").Names; len(got) != 1 || got[0] != name {
					t.Errorf("配置串值 %v, want %s", got, name)
				}
			}
		})
	}
	wg.Wait()
}

type customSection struct {
	Size int
}

func (s *customSection) Key() string { return "custom" }
func (s *customSection) Target() any { return s }
func (s *customSection) Validate(cfg *Config) error {
	if s != MustSection[customSection](cfg, "custom") {
		return errors.New("未绑定本次配置")
	}
	if s.Size < 0 {
		return errors.New("size 配置非法")
	}
	s.Size++
	return nil
}

func TestReloadCustomSection(t *testing.T) {
	dest := &customSection{}
	reg := NewRegistry().Register(dest)
	file := filepath.Join(t.TempDir(), "custom.yml")
	load := func(value string) (*Config, error) {
		if err := os.WriteFile(file, []byte("custom: {size: "+value+"}"), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(file, reg)
	}
	first, err := load("10")
	if err != nil || dest.Size != 11 {
		t.Fatalf("校验结果未保存 %v %v", dest, err)
	}
	for _, bad := range []string{"-1", "invalid"} {
		if _, err = load(bad); err == nil || dest.Size != 11 {
			t.Fatalf("加载失败应保留上次配置 %v %v", dest, err)
		}
	}
	if _, err = load("20"); err != nil || dest.Size != 21 || MustSection[customSection](first, "custom").Size != 11 {
		t.Fatalf("旧快照不应被覆盖 %v %v", dest, err)
	}
}
