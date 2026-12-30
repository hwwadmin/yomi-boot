package boot

import (
	_ "embed"
	"fmt"
)

//go:embed banner.txt
var banner string

// Banner 将内嵌的启动横幅输出到控制台。
func Banner() {
	fmt.Print(banner)
}
