package base

import (
	"context"

	"github.com/hwwadmin/yomi-boot/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
)

const MaskingName = "masking"

func MaskingDefinition() plugin.Definition {
	return plugin.Configured(MaskingName, MaskingSectionKey, func(c *MaskingConfig) plugin.Spec {
		return plugin.Value(Masking, nil, func(context.Context, plugin.Scope) (*masking.Service, error) {
			return masking.New(c.ToConfig())
		}, nil)
	})
}
