# 认证模式

部署模式仍为 `PRINT_PORTAL_AUTH_MODE=token|fnos`。新版 fnOS 包可以同时开放两种独立的 Web 认证入口，详见[双入口配置](FNOS_DIRECT.md)；不会为此启动第二套业务服务。

## 1. 独立版：Token 登录

```env
PRINT_PORTAL_AUTH_MODE=token
ADMIN_TOKEN=<访问令牌>
```

直接启动 `printd` 的开发环境也必须设置非空 Token（或用 `ADMIN_TOKEN_FILE` 提供）；不再支持留空来跳过验证。不要同时设置 Token 和密钥文件。

流程：

```text
打开 / → 输入访问 Token
 → POST /api/auth/login 校验
 → Token 保存到当前浏览器 sessionStorage
 → 后续 API 自动携带 X-Admin-Token
```

行为：

- 入口配置和登录等公开端点除外，业务 API 需要认证
- 未登录访问任意页面会跳转到登录页
- 管理接口仍需要管理员权限
- 登录页地址：`/admin/login`
- 适合普通 Docker / 非 fnOS 部署

## 2. fnOS 版：飞牛统一网关认证

```env
PRINT_PORTAL_AUTH_MODE=fnos
PRINTD_SOCKET=/run/print-portal/app.sock
```

应用需要以 fnOS 统一网关入口运行：

```text
fnOS 用户 → 飞牛统一网关 → app.sock → printd
```

网关转发请求时携带：

```text
X-Trim-Userid
X-Trim-Isadmin
X-Trim-Username
```

行为：

- `X-Trim-Userid` 缺失：API 返回 401
- `X-Trim-Isadmin != true`：管理 API 返回 403
- 不需要用户输入 `ADMIN_TOKEN`
- 必须先登录 fnOS
- `X-Trim-*` 身份头只在 `PRINTD_SOCKET`（飞牛网关 Unix Socket）上被信任
- 默认未启用普通入口：HTTP 8088 不提供普通业务登录（全返回 401）；显式启用后，HTTP 一侧只用 Token，绝不信任飞牛身份头。
- 静态页面在缺少身份头时会 302 到飞牛网关入口，触发 fnOS 登录/授权
- fnOS 部署默认监听 `0.0.0.0:8088` 便于局域网直接访问（或配合反代），切勿将 8088/8631 直接映射到公网

应用包：

- [正式 FPK 模板](../deployments/fnos-app/print-portal)
- `ui/config` 使用 `gatewayPrefix` + `gatewaySocket`
- `docker-compose.yaml` 设置 `PRINT_PORTAL_AUTH_MODE=fnos`

## 3. 两种模式对比

| 项目 | token | fnos |
|---|---|---|
| 登录方式 | Print Portal Token | fnOS 登录态 |
| 鉴权 Header | `X-Admin-Token` | `X-Trim-Userid` |
| 管理权限 | ADMIN_TOKEN | `X-Trim-Isadmin=true` |
| 入口 | 8088 端口 | fnOS 统一网关 Unix Socket |
| 适合 | 普通 Docker / 本地 | fnOS 应用中心 |

## 4. 构建与部署

独立版：

```bash
docker compose -f docker-compose.local.yml up -d
```

fnOS 应用中心版使用[正式 FPK](FNOS_PACKAGE.md)，根目录的 `docker-compose.fnos.yml` 是独立 Token/反代部署示例，不是 FPK 的网关配置。
