package plugin

import (
	"testing"

	"github.com/hwwadmin/yomi-boot/capability"
)

type (
	reader interface{ Read() string }
	impl   struct{}
)

func (*impl) Read() string { return "ok" }

func TestCapabilityIdentity(t *testing.T) {
	p := capability.Define[reader]("example").Port()
	var empty *impl
	if p.Accepts(empty) || p.Accepts(nil) || p.Accepts(1) || !p.Accepts(&impl{}) {
		t.Fatal("must accept only a non-nil implementation")
	}
	if p == capability.Define[*impl]("example").Port() || p == capability.Define[reader]("other").Port() {
		t.Fatal("lost type or namespace")
	}
}
