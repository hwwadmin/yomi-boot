package config

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type sample struct {
	Name  string
	Batch int
}

func (s sample) Validate() error {
	if s.Batch < 0 {
		return errors.New("bad batch")
	}
	return nil
}

func TestFailedReloadPreservesLastGoodConfig(t *testing.T) {
	first, second := sample{}, sample{}
	sections := []Section{Bind("worker", &first), Bind("jobs", &second)}
	file := filepath.Join(t.TempDir(), "unit.yml")
	load := func(body string) error {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(file, sections...)
	}
	if err := load("worker: {name: first, batch: 10}\njobs: {batch: 2}"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"-1", "invalid"} {
		err := load("worker: {name: second}\njobs: {batch: " + bad + "}")
		if err == nil || first.Name != "first" || first.Batch != 10 || second.Batch != 2 {
			t.Fatal(first, second, err)
		}
	}
	if err := load("worker: {name: third}"); err != nil || first.Name != "third" || first.Batch != 0 || second.Batch != 0 {
		t.Fatal(first, second, err)
	}
}

type example struct {
	Limit *int
	Tags  []string
	Names map[string]string
}

func (v example) Validate() error {
	if *v.Limit < 0 {
		return errors.New("negative limit")
	}
	return nil
}

func TestReloadIsolatesNestedSettings(t *testing.T) {
	n := 7
	dest := example{Limit: &n, Tags: []string{"initial"}, Names: map[string]string{"key": "default"}}
	binding := Bind("options", &dest)
	path := filepath.Join(t.TempDir(), "config.yml")
	load := func(body string) error {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(path, binding)
	}
	err := load("options: {limit: 10, tags: [first], names: {key: one}}")
	if err != nil {
		t.Fatal(err)
	}
	old := dest
	if err = load("options: {limit: -2, tags: [bad], names: {key: bad}}"); err == nil {
		t.Fatal("应拒绝错误配置")
	}
	if *dest.Limit != 10 || dest.Tags[0] != "first" || dest.Names["key"] != "one" {
		t.Fatalf("目标未回滚: %+v", dest)
	}
	err = load("{}")
	if err != nil {
		t.Fatal(err)
	}
	now := dest
	if *now.Limit != 7 || now.Tags[0] != "initial" || now.Names["key"] != "default" {
		t.Fatalf("未恢复注册时默认值: %+v", now)
	}
	if *old.Limit != 10 || old.Tags[0] != "first" || old.Names["key"] != "one" {
		t.Fatalf("旧快照被修改: %+v", old)
	}
}

type options struct{ Names []string }

func (options) Validate() error { return nil }

func TestReloadConcurrentSnapshots(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		file := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(file, []byte("options: {names: ["+name+"]}"), 0o600); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for range 5 {
				var cfg options
				err := Load(file, Bind("options", &cfg))
				if err != nil {
					t.Error(err)
					return
				}
				if got := cfg.Names; len(got) != 1 || got[0] != name {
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

func (s *customSection) Validate() error {
	if s.Size < 0 {
		return errors.New("size 配置非法")
	}
	s.Size++
	return nil
}

func TestReloadCustomSection(t *testing.T) {
	dest := &customSection{}
	binding := Bind("custom", dest)
	file := filepath.Join(t.TempDir(), "custom.yml")
	load := func(value string) error {
		if err := os.WriteFile(file, []byte("custom: {size: "+value+"}"), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(file, binding)
	}
	err := load("10")
	first := *dest
	if err != nil || dest.Size != 11 {
		t.Fatalf("校验结果未保存 %v %v", dest, err)
	}
	for _, bad := range []string{"-1", "invalid"} {
		if err = load(bad); err == nil || dest.Size != 11 {
			t.Fatalf("加载失败应保留上次配置 %v %v", dest, err)
		}
	}
	if err = load("20"); err != nil || dest.Size != 21 || first.Size != 11 {
		t.Fatalf("旧快照不应被覆盖 %v %v", dest, err)
	}
}
