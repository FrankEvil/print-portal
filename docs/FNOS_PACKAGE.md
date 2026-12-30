# fnOS 应用包 / 上架说明

## 1. 仓库定位

`https://github.com/conversun/fnos-apps` 是一个**第三方 fnOS 应用打包仓库**，使用 `.fpk` 格式发布应用，不是 fnOS 官方应用商店的提交后台。

它的工作方式：

1. 在 `apps/<slug>/fnos/` 定义应用元数据、Docker Compose、UI、权限和向导
2. 在 `scripts/apps/<slug>/` 定义构建合约
3. CI 构建 `.fpk` 并发布 Release
4. 用户下载 `.fpk` 后在 fnOS 应用中心手动安装

## 2. 本项目的 fnOS 包

本仓库已准备：

```text
deployments/fnos-app/
├── print-portal/                 # 复制到 fnos-apps/apps/print-portal
│   ├── fnos/
│   │   ├── manifest
│   │   ├── cmd/main
│   │   ├── cmd/service-setup
│   │   ├── docker/docker-compose.yaml
│   │   ├── config/privilege
│   │   ├── config/resource
│   │   ├── ui/config
│   │   ├── wizard/install
│   │   ├── print-portal.sc
│   │   ├── health.json
│   │   └── ICON*.PNG
│   └── README.md
└── scripts/apps/print-portal/    # 复制到 fnos-apps/scripts/apps/print-portal
```

## 3. 必要的镜像发布

fnOS 的 Docker 应用包**不包含应用镜像本身**，只包含 `docker-compose.yaml`。安装时 fnOS 会从镜像仓库拉取：

```text
ghcr.io/frankevil/print-portal:${VERSION}
```

默认镜像地址为阿里云杭州 ACR（`registry.cn-hangzhou.aliyuncs.com/frankevil/print-portal:${VERSION}`），国内直连满速；安装前由 `cmd/service-setup` 自动支持多源兜底预拉取（`registry.cn-hangzhou.aliyuncs.com` → `ghcr.nju.edu.cn` → `ghcr.1ms.run` → `ghcr.io`）。如需指定其他仓库，设置 `PRINT_PORTAL_IMAGE`：

```bash
PRINT_PORTAL_IMAGE=ghcr.io/frankevil/print-portal:0.7.3
```

因此上架前必须：

1. 构建并推送镜像

```bash
# 示例：在项目根目录构建 linux/amd64,linux/arm64 双架构镜像
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  --provenance=false --sbom=false \
  -f deployments/Dockerfile \
  -t ghcr.io/<你的 GitHub 用户名>/print-portal:0.7.3 \
  --push .
```

2. 把 `deployments/fnos-app/print-portal/fnos/docker/docker-compose.yaml` 中的占位地址替换为实际镜像地址
3. 确认镜像公开可拉取，或在 fnOS Docker 中配置对应仓库认证

如果没有镜像仓库，`.fpk` 只能在本机已有镜像的环境下测试，不能发给别人安装。

## 4. 构建 fpk

仓库自带打包脚本，不需要 fnOS 工具链：

```bash
bash scripts/build-fpk.sh
```

脚本会从 `deployments/fnos-app/print-portal/fnos/manifest` 读取版本号，把
`docker-compose.yaml` 里的 `${VERSION}` 替换成实际版本，计算 `app.tgz` 的 MD5
写回 manifest 的 `checksum` 字段，然后生成：

```text
dist/print-portal_<version>_<platform>.fpk
```

指定版本或平台：

```bash
VERSION=0.7.3 PLATFORM=all bash scripts/build-fpk.sh
```

## 5. fnOS 应用包注意事项

- `service_port=8088`：应用中心打开 Web 的端口；如与已有应用冲突，可改成其他端口并同步修改 `PRINTD_ADDR`、`ui/config`、`.sc`
- `8631`：IPP 端口，已写入 `.sc`，建议只允许局域网访问
- `network_mode: host`：保留 USB、mDNS、局域网发现能力
- `privileged: true` 和 `/dev/bus/usb`：USB 打印机需要
- `config/resource` 中的 `docker-project` 让 fnOS 管理 Compose 生命周期
- 初装默认只走飞牛登录，不需要 Token。要让普通浏览器使用同一个后端，请在应用的配置向导单独开启，详见[共存、反代和回滚](FNOS_DIRECT.md)。
- fnOS 应用包默认以应用用户运行；宿主机 CUPS / USB 权限由容器和 `privileged` 处理

## 6. 当前本地测试包

[GitHub Releases](https://github.com/FrankEvil/print-portal/releases/latest) 的 Assets 提供通用 FPK 下载；本地 `dist/print-portal_0.7.3_all.fpk` 为对应构建产物（`platform=all`，同时支持 x86 与 ARM64 fnOS），默认镜像地址为 `registry.cn-hangzhou.aliyuncs.com/frankevil/print-portal:0.7.3`（包含 `linux/amd64` + `linux/arm64` 双架构镜像与双入口配置向导）。

正式上架前请完成：

- [ ] 发布 `print-portal` 镜像
- [ ] 替换 compose 镜像地址
- [ ] 将包复制到 `conversun/fnos-apps` 对应目录
- [ ] 构建 x86 / arm 产物（如需要）
- [ ] 在 fnOS 上实际安装测试
- [ ] 确认 8088 / 8631 端口和防火墙规则

## 7. GitHub Actions 自动构建镜像和发布 FPK

仓库已包含：

```text
.github/workflows/docker-publish.yml
```

推送 `main` 或 tag `v0.7.3` 后，会在 GitHub Actions 中构建并推送（`linux/amd64,linux/arm64` 双架构）：

```text
ghcr.io/frankevil/print-portal:latest
ghcr.io/frankevil/print-portal:0.7.3
ghcr.io/frankevil/print-portal:sha-<commit>
```

若在仓库 Secrets 中配置了阿里云 ACR 凭证（`ACR_USERNAME`、`ACR_PASSWORD`），工作流会在同一次构建中同步推送：

```text
registry.cn-hangzhou.aliyuncs.com/frankevil/print-portal:latest
registry.cn-hangzhou.aliyuncs.com/frankevil/print-portal:0.7.3
registry.cn-hangzhou.aliyuncs.com/frankevil/print-portal:sha-<commit>
```

首次发布后，需要在 GitHub Packages 页面及阿里云 ACR 仓库中把镜像设置为 **公开（Public）**，否则 fnOS 应用中心无法匿名拉取。


### 自动发布流程

- 向远端推送 `vX.Y.Z` 标签（可带预发布后缀）后，Actions 构建并推送 amd64 / arm64 镜像，执行 FPK 打包与配置测试。
- 镜像构建成功且 GHCR 的双架构清单公开可访问后，自动选择镜像源：仅在 ACR 参与本次构建、公开可访问且两种架构镜像清单与 GHCR 一致时使用 ACR；否则使用 GHCR。FPK 的 Compose 和预拉取脚本保持同一默认源。
- 生成通用 `print-portal_<version>_all.fpk` 与 SHA-256 文件，并在已有 Git 标签上自动创建 GitHub Release、上传附件及复核公开下载文件。已发布的同名 FPK 不会被覆盖；已存在的草稿也不会被自动公开。
- 普通 main 分支推送仍只发布镜像、验证 FPK 配置，不创建 Release。可在 Actions 中查看结果；包结构和镜像清单验证不等于真机安装测试。

以后只需打标签并推送（实际版本号以本次发布为准）：

```bash
git tag v0.7.4
git push origin v0.7.4
```

本地构建时依然默认 ACR；若需要指定 GHCR，可使用 `IMAGE_REGISTRY=ghcr.io VERSION=0.7.4 PLATFORM=all bash scripts/build-fpk.sh`。
