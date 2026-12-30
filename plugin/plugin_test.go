package plugin

import (
	"slices"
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

func TestWithOptionalPreservesOriginalAndRequiredPorts(t *testing.T) {
	required := capability.Define[int]("required").Port()
	first := capability.Define[int]("first").Port()
	second := capability.Define[int]("second").Port()
	third := capability.Define[int]("third").Port()
	shared := []capability.Port{first, third}
	base := Fixed("test", Spec{Mode: ModeEnabled, Requires: []capability.Port{required}, Optional: shared[:1]})
	ports := []capability.Port{required, first, second, second}
	derived := base.WithOptional(ports...).WithOptional(third, second)
	ports[2] = first
	for range 2 {
		s, err := derived.Select(nil)
		if err != nil || !slices.Equal(s.Requires, []capability.Port{required}) ||
			!slices.Equal(s.Optional, []capability.Port{first, second, third}) {
			t.Fatalf("derived = %+v, err = %v", s, err)
		}
		s.Optional[0] = required
	}
	s, err := base.Select(nil)
	if err != nil || !slices.Equal(s.Optional, []capability.Port{first}) || shared[1] != third {
		t.Fatalf("original = %+v, backing = %v, err = %v", s, shared, err)
	}
}
