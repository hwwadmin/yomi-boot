package maskingplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
)

const Name = "masking"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		return plugin.Value(base.Masking, nil, func(context.Context, plugin.Scope) (*masking.Service, error) {
			return masking.New(c.ToConfig())
		}, nil)
	})
}
