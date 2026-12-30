package base

import (
	"slices"
	"testing"

	"github.com/hwwadmin/yomi-boot/appctx"
	"github.com/hwwadmin/yomi-boot/masking"
)

func TestConfigDefaults(t *testing.T) {
	cfg := Config{App: AppConfig{Name: "orders", Env: "test", Version: "1.0"}}
	want := appctx.Config{Name: "orders", Env: "test", Version: "1.0", Timezone: "UTC"}
	if got := cfg.App.ToConfig(); got != want {
		t.Fatalf("app = %+v, want %+v", got, want)
	}
	if !cfg.Log.ToConfig().MaskSensitive {
		t.Fatal("日志脱敏应默认开启")
	}
	cfg.Log.MaskSensitive = new(false)
	if cfg.Log.ToConfig().MaskSensitive {
		t.Fatal("显式关闭日志脱敏未生效")
	}
}

func TestMaskingRuleConversion(t *testing.T) {
	cfg := MaskingConfig{Rules: []RuleBootConfig{
		{Keys: []string{"phone", "mobile"}, Strategy: masking.StrategyKeepEdges, KeepHead: 3, KeepTail: 4},
		{Keys: []string{"email"}, Strategy: masking.StrategyRedact},
	}}
	got := cfg.ToConfig()
	if len(got.Rules) != len(cfg.Rules) {
		t.Fatalf("rules = %d, want %d", len(got.Rules), len(cfg.Rules))
	}
	for i, rule := range got.Rules {
		want := cfg.Rules[i]
		if !slices.Equal(rule.Keys, want.Keys) || rule.Strategy != want.Strategy ||
			rule.KeepHead != want.KeepHead || rule.KeepTail != want.KeepTail {
			t.Errorf("rule %d = %+v, want %+v", i, rule, want)
		}
	}
}
