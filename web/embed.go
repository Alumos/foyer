// Package web 把前端构建产物嵌入服务二进制。
package web

import (
	"embed"
	"io/fs"
)

// dist/.gitkeep 保证没有构建前端时 Go 代码也能编译。
//
//go:embed all:dist
var dist embed.FS

func Files() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return files
}
