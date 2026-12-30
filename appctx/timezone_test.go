package appctx

import (
	"testing"
	"time"
)

func TestApplicationTimezone(t *testing.T) {
	original := time.Local
	for name, want := range map[string]string{"Asia/Shanghai": "Asia/Shanghai", "": "UTC", "utc": "UTC"} {
		loc, err := LoadTimezone(name)
		if err != nil || loc.String() != want {
			t.Fatalf("zone=%q loc=%v err=%v", name, loc, err)
		}
	}
	for _, tz := range []string{"Local", "local", "Mars/Base"} {
		if _, err := LoadTimezone(tz); err == nil {
			t.Fatalf("expected invalid timezone %q", tz)
		}
	}
	if time.Local != original {
		t.Fatal("changed process timezone")
	}
}
