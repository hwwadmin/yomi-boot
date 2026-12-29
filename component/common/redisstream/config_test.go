// Package redisstream 配置单测
//
// @author zwei
package redisstream

import (
	"testing"
	"time"
)

func TestConfigValidate_ZeroConfig(t *testing.T) {
	t.Parallel()
	cfg := Config{}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("zero config should pass: %v", err)
	}
}

func TestConfigValidate_RejectsNegative(t *testing.T) {
	t.Parallel()
	neg := int64(-1)
	cfg := Config{
		DefaultMaxLen: &neg,
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for negative default_maxlen")
	}
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()
	cfg := Config{}
	if got := cfg.DefaultMaxLenOrDefault(); got != 0 {
		t.Fatalf("DefaultMaxLenOrDefault=%d want 0 (no trim)", got)
	}
	zero := int64(0)
	cfg.DefaultMaxLen = &zero
	if got := cfg.DefaultMaxLenOrDefault(); got != 0 {
		t.Fatalf("explicit 0 DefaultMaxLen should stay 0, got %d", got)
	}
	limit := int64(100_000)
	cfg.DefaultMaxLen = &limit
	if got := cfg.DefaultMaxLenOrDefault(); got != limit {
		t.Fatalf("explicit DefaultMaxLen=%d want %d", got, limit)
	}
	if cfg.CountOrDefault() != defaultCount {
		t.Fatalf("CountOrDefault=%d want %d", cfg.CountOrDefault(), defaultCount)
	}
}

func TestConfigValidate_RejectsOtherNegatives(t *testing.T) {
	t.Parallel()
	cases := []Config{
		{BlockMS: -1},
		{Count: -1},
		{ClaimMinIdleMS: -1},
		{ClaimIntervalMS: -1},
		{StopTimeoutMS: -1},
		{PublishWorker: PublishWorkerConfig{Size: -1}},
		{PublishWorker: PublishWorkerConfig{SubmitTimeoutSeconds: -1}},
	}
	for _, cfg := range cases {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("expected error for %+v", cfg)
		}
	}
}

func TestPublishWorkerConfigValidate(t *testing.T) {
	t.Parallel()
	cfg := Config{
		PublishWorker: PublishWorkerConfig{
			WorkNum: -1,
		},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for negative publish_worker.work_num")
	}
}

func TestPublishWorkerSendTimeout(t *testing.T) {
	t.Parallel()
	if got := (PublishWorkerConfig{}).SendTimeout(); got != defaultPublishSendTimeout {
		t.Fatalf("未配置发送超时 = %v, want %v", got, defaultPublishSendTimeout)
	}
	if got := (PublishWorkerConfig{SendTimeoutSeconds: 8}).SendTimeout(); got != 8*time.Second {
		t.Fatalf("发送超时 = %v, want 8s", got)
	}
	if err := (PublishWorkerConfig{SendTimeoutSeconds: -1}).Validate(); err == nil {
		t.Fatal("send_timeout_seconds 为负应返回错误")
	}
}
