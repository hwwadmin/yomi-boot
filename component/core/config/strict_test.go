package config_test

import (
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/core/config"
)

func TestRejectUnknownSectionField(t *testing.T) {
	_, err := config.LoadConfig(writeTempYAML(t, "http:\n  portr: 80\n"), testRegistry())
	if err == nil || !strings.Contains(err.Error(), "portr") {
		t.Fatalf("unknown field: %v", err)
	}
}
