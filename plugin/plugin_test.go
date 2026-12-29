package plugin

import "testing"

type (
	reader interface{ Read() string }
	impl   struct{}
)

func (*impl) Read() string { return "ok" }

func TestCapabilityIdentity(t *testing.T) {
	p := Define[reader]("example").Port()
	var empty *impl
	if p.Accepts(empty) || p.Accepts(nil) || p.Accepts(1) || !p.Accepts(&impl{}) {
		t.Fatal("must accept only a non-nil implementation")
	}
	if p == Define[*impl]("example").Port() || p == Define[reader]("other").Port() {
		t.Fatal("lost type or namespace")
	}
}
