# Nimote Connect 当前架构

[English](current-architecture.en.md)

商业包在同一个用户账户下安装两个服务。macOS 使用 launchd 用户代理，Linux 使用 systemd 用户单元。Host 可通过现有 SSH 独立使用，Connect 负责设备绑定和显式开启的公网传输。

## 源码与职责

| 组件 | 职责与入口 |
| --- | --- |
| Connect CLI | 登录、解绑、启动、状态和服务管理。[cmd/nimote-connect](../../cmd/nimote-connect) · [internal/cli](../../internal/cli) |
| Connect 服务 | 设备绑定的本地存储、HTTPS 控制面客户端、daemon 锁和生命周期、在线注册与重试、租约和公钥授权。[internal/auth](../../internal/auth) · [internal/daemon](../../internal/daemon) · [internal/controlplane](../../internal/controlplane) |
| 可选公网数据面 | Tailcat / WireGuard 可走直连或 DERP，目标限定在本机 OpenSSH。自建 DERP 的准入适配器单独构建、独立部署。[internal/tailcattransport](../../internal/tailcattransport) · [cmd/nimote-derp-admission](../../cmd/nimote-derp-admission) |
| 公共 Host 核心 | 任务、终端、Agent、审批、会话、worktree、Git diff、验证证据、SSH/RPC、GUI、MCP、SDK 与插件。唯一源码在 [NimoteHost Community](https://github.com/mobiledevloperlab/nimotehost)。 |
| 商业 Host | 本仓库的 Host 入口链接固定版本的核心，并注册 /v1/github-tasks。Issue 派发、状态流转、失败恢复和 PR 操作复用 Host 的权限、回执、worktree 与验证能力。[cmd/nimotehost](../../cmd/nimotehost) · [internal/githubworkflow](../../internal/githubworkflow) |
| 构建与打包 | Go 模块版本由 go.mod 和 go.sum 项锁定。完整 SHA 另作打包时的 GUI 源码与许可来源。归档含两个 CLI、双层清单、用户手册与许可证。桌面包另含 Host GUI。[版本固定](../../config/host-source-revision.txt) · [脚本索引](../../scripts/README.md) |

## 请求路径

```mermaid
flowchart LR
  User["SSH / 用户自有 Tailscale"] --> SSH["本机 OpenSSH"]
  Client["匹配的 Connect 客户端"] -->|"设备码、发现、授权"| CP["外部 HTTPS 控制面"]
  Connect["nimote-connect 用户服务"] -->|"绑定、可选公网注册与租约"| CP
  Client -->|"显式启用时的 Tailcat 直连或 DERP"| Connect
  Connect -->|"公网模式仅转发 127.0.0.1:22"| SSH
  SSH -->|"协议 1 RPC"| Host["nimotehost 用户服务"]
  Host --> Workflow["商业 GitHub Issue 编排"]
```

- 默认模式读取已保存的设备绑定并维持本地服务。显式启用远程访问，或在用户尚未选择时通过服务环境设置 `NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT=1`，才启动 Tailcat、检查本机 OpenSSH 22 端口并注册公网连接元数据。路由器映射只指向 Connect 的 WireGuard UDP 监听端口。设备码登录本身仍需控制面。[部署指南](../../deploy/nimote-connect/README.md)
- 公网路径使用设备凭据、客户端公钥策略和有界租约。Connect 提交 OpenSSH 主机公钥，匹配客户端负责核对指纹。单个 peer 撤销时移除该 peer 并关闭其代理连接。Host 策略租约失效会关闭整个 transport。DERP 准入回调在新握手时检查节点授权。
- Host RPC 走现有 SSH 桥，Host HTTP 仅监听回环。Connect 的设备绑定和 Host 的会话、审批、任务及 worktree 各自保存。升级沿用现有路径。Community 可保留旧 Issue 数据，并将两个 GitHub 能力字段报告为关闭。
- 桌面的「使用我的 Tailscale」可按已绑定设备同步独立的 SSH 入口。手机直接使用用户 tailnet，并继续通过现有 SSH 桥访问 Host。[配置教程](../guides/personal-tailscale.md) · [独立连接架构](personal-tailscale.md)
- 控制面和移动端由各自部署提供。仓库内的 Go PoC 用于验证连接流程，外部兼容性和生产部署状态见[当前验收范围](../status.md)。

## 交付边界

Community 独立构建和维护，使用 community-v 标签的预发行渠道。商业包由 Connect 打包，承接商业 Host 的升级。既有 v2.4.1 完整版使用原稳定入口。本仓库公开的 Connect 源码包含 GitHub Issue 编排，采用 [Apache-2.0](../../LICENSE)。第三方代码保留各自的许可证。生产运维记录和部署凭据由服务运营方保管。
