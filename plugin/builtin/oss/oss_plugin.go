package ossplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/oss"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/storage"
)

const Name = "oss"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		return plugin.Value(storage.Primary, nil, func(context.Context, plugin.Scope) (oss.Storage, error) { return oss.New(c.ToConfig()) }, nil)
	})
}
