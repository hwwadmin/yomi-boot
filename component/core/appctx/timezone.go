package appctx

import (
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// LoadTimezone 返回应用自己的时区，避免在运行中修改进程全局 time.Local。
func LoadTimezone(name string) (*time.Location, error) {
	tz := strings.TrimSpace(name)
	if tz == "" || strings.EqualFold(tz, DefaultTimezone) {
		return time.UTC, nil
	}
	if strings.EqualFold(tz, "Local") {
		return nil, errors.New("时区不支持 Local，请使用 IANA 时区名")
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, errors.Wrap(err, "加载时区失败: %s", tz)
	}
	return loc, nil
}
