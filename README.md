<img src="assets/brand/icon.svg" width="72" alt="">

# Foyer

自托管的网盘媒体库。影片留在 115，播放器以 Emby 协议接入。

目前有界面骨架和管理员登录，还不能连接 115 或播放影片。

- [产品需求与界面](docs/product.md)
- [架构](docs/architecture.md)
- [功能清单](docs/features.md)
- [路线图](docs/roadmap.md)
- [开发流程](CONTRIBUTING.md)
- [更新日志](CHANGELOG.md)

## 开发

需要 Go 1.27.5 以上、Node 26、make 和 C 编译器（编译 ffprobe 用）。

```sh
make dev
```

打开 <http://127.0.0.1:5173>。第一次运行会下载依赖和 PostgreSQL，并从源码编译 ffprobe，全部放在 `.dev/` 和 `web/node_modules/`；多个工作树共用主目录 `.dev/` 里的缓存，数据库各用各的。改 Go 代码后需要重新运行，前端改动即时生效。

| 命令 | 作用 |
| --- | --- |
| `make check` | 格式、vet、前端类型与规范检查 |
| `make test` | Go 测试，会启动一个临时 PostgreSQL |
| `make progress` | 在 <http://127.0.0.1:5190> 实时查看开发进度 |
| `make build` | 构建前端并生成 `.dev/bin/foyer` |

## 配置

| 环境变量 | 默认值 |
| --- | --- |
| `FOYER_DATABASE_URL` | 必填，`postgres://` 地址 |
| `FOYER_DATA_DIR` | 必填，存放加密密钥；镜像内为 `/data`，要挂载并和数据库一起备份 |
| `FOYER_LISTEN_ADDR` | `127.0.0.1:8080`，镜像内为 `0.0.0.0:8080` |
| `FOYER_LOG_LEVEL` | `info`，可选 `debug`、`warn`、`error` |
| `FOYER_DRIVE_READONLY` | `false`，设为 `true` 时不整理，也不把识别失败的文件移到“未识别”，开发时用 |
| `FOYER_FFPROBE` | 从 `PATH` 里找 `ffprobe`，镜像内已经设好 |

## 部署

参考 [compose.example.yaml](compose.example.yaml)。启动后马上打开网页创建管理员：在那之前，谁先打开谁就能创建。目前建议只在内网使用。

## 许可证

[AGPL-3.0](LICENSE)
