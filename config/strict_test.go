package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/config"
)

func TestRejectUnknownSectionField(t *testing.T) {
	_, err := config.LoadConfig(writeTempYAML(t, "http:\n  portr: 80\n"), testRegistry())
	if err == nil || !strings.Contains(err.Error(), "portr") {
		t.Fatalf("unknown field: %v", err)
	}
}

func TestDecodeExtensionOptions(t *testing.T) {
	var opts struct {
		Timeout time.Duration `mapstructure:"timeout"`
		Names   []string      `mapstructure:"names"`
		Enabled bool          `mapstructure:"enabled"`
	}
	if err := config.Decode(map[string]any{"timeout": "150ms", "names": "one,two", "enabled": "true"}, &opts); err != nil {
		t.Fatal(err)
	}
	if opts.Timeout != 150*time.Millisecond || strings.Join(opts.Names, "/") != "one/two" || !opts.Enabled {
		t.Fatalf("decoded %#v", opts)
	}
	for _, input := range []map[string]any{{"enabled": 1}, {"enabled": "yes"}, {"typo": "value"}} {
		if err := config.Decode(input, &opts); err == nil {
			t.Fatalf("invalid options accepted: %v", input)
		}
	}
}
