// Command pi-go-api 是 pi-go 的控制面入口。
//
// 目前只打印版本信息：用于确认 Go module 可构建、以及 GOOS/GOARCH 交叉编译链路
// 可用。沙箱生命周期控制等实际逻辑尚未实现。
package main

import (
	"flag"
	"fmt"
	"runtime"
)

// version 在构建时通过 -ldflags "-X main.version=v0.1.0" 注入，默认是 dev。
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "打印版本信息后退出")
	flag.Parse()

	fmt.Printf("pi-go api %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())

	if *showVersion {
		return
	}
}
