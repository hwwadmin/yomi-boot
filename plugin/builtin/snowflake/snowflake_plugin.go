package snowflakeplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

const Name = "snowflake"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		return plugin.Value(ids.Primary, nil, func(context.Context, plugin.Scope) (snowflake.Generator, error) {
			return snowflake.NewGenerator(int64(c.ToConfig().WorkerID))
		}, nil)
	})
}
