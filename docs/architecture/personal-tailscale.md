# 个人 Tailscale 连接架构

个人 Tailscale 在每个 NimoteConnect 设备绑定上附加一个可选的 SSH 入口。Connect 控制面负责同步和发现，用户的 tailnet 负责网络传输，OpenSSH 负责登录，Host 通过既有 SSH RPC 处理会话和任务。实际配置步骤见[个人 Tailscale 教程](../guides/personal-tailscale.md)。

## 控制面与数据面

```mermaid
flowchart LR
    GUI["NimoteConnect 桌面连接向导"] -->|"读取本机地址与状态"| TS["桌面 Tailscale CLI"]
    GUI -->|"设备凭据 + HTTPS 同步"| CP["Nimote Connect 控制面"]
    Mobile["手机 NimoteCode"] -->|"账号凭据 + HTTPS 发现与取配置"| CP
    Mobile -->|"用户 tailnet 上的 SSH TCP"| SSH["电脑 OpenSSH"]
    SSH -->|"已有 SSH 命令与协议 1 RPC"| Host["NimoteHost API<br/>127.0.0.1:47831（默认）"]
```

| 组件 | 当前职责 |
| --- | --- |
| NimoteConnect 桌面与 CLI | 向导调用 `nimoteconn personal-tailscale`。本机检测读取官方 CLI 的机器可读状态，并结合系统监听信息和 SSH 握手检查端口。配置以现有设备凭据经 HTTPS 同步。[桌面向导](../../desktop/nimotehost-gui/personal_tailscale.go.in) · [CLI](../../internal/tailscalewizard/command.go) · [本机检测](../../internal/personaltailscale/detect.go) |
| Connect 后台服务 | `com.nimote.connect` 在 macOS 管理设备绑定和可选的原 Connect 公网传输。个人 Tailscale 入口的发布由 CLI 调用控制面，跟后台服务的公网在线状态独立。[服务架构](current-architecture.md) |
| NimoteCode | 登录后显示当前账号绑定的设备。在选用个人 Tailscale 时取最新端点，进行普通 SSH 连接，沿用 SSH 凭据和设备主机密钥校验。 |
| 用户的 Tailscale | 两端各用官方 Tailscale 应用登录，网络通过 tailnet grants 或 ACL 放行。IP 优先可避开 DNS 故障。有可用的同步域名时，客户端也可显式选择 MagicDNS。[连接到设备](https://tailscale.com/docs/how-to/connect-to-devices) |
| OpenSSH 与 Host | SSH 用电脑上的系统账户认证。登录后可调用安装好的 `nimotehost`，再访问该账户在本机运行的 Host。Host HTTP API 保持回环监听和既有鉴权。 |

### 与原 Connect 公网模式的关系

- 原 Connect 路由依旧使用 Tailcat/WireGuard，按原先的直连或 DERP 逻辑把流量送到电脑的 `127.0.0.1:22`。公开数据面仍由 `NIMOTE_CONNECT_ENABLE_PUBLIC_TRANSPORT=1` 显式开启。
- 个人 Tailscale 使用官方 Tailscale 客户端与用户自己的 tailnet，手机连接的是电脑的 Tailscale 地址和实际 SSH 端口。这个过程独立于 Connect 公网开关、Connect 的 DERP Map 和自建 DERP 准入。设备即使未注册原 Connect 公网在线状态，也可在配置同步成功后提供个人 Tailscale 入口。
- 用户 tailnet 内，Tailscale 可自己决定直连、Peer Relay 或 DERP。请分别验收这条路径和 Connect 的自管中继。[Tailscale 连接类型](https://tailscale.com/docs/reference/connection-types) · [DERP 部署](../../deploy/nimote-connect/README.md)

## 设备绑定、同步与撤销

1. **绑定**。电脑向控制面申请一次性代码。手机的 NimoteCode 账号批准后，电脑取得设备 ID 和设备凭据。凭据保存在电脑的私有绑定文件中，macOS 通常为 `~/Library/Application Support/nimote-connect/device-binding.json`，Linux 通常为 `${XDG_CONFIG_HOME:-$HOME/.config}/nimote-connect/device-binding.json`。已有绑定的后续请求使用绑定里保存的控制面 URL。
2. **同步**。桌面识别当前 Tailscale 地址，用户显式启用或更新。控制面对设备 ID 和设备凭据进行检查，在对应账号的设备文档写入可选的 `tailscale` 字段。一次发布同步一个 IP 和一个端口。控制面限制地址为 Tailscale 地址段，端口须在 1–65535，MagicDNS 可选，格式为有效的 `.ts.net` 全名。
3. **发现**。设备列表用 `hasPersonalTailscale` 标示可用入口，用 `hasPersonalTailscaleMagicDns` 标示可用域名。手机实际发起连接时按账号和设备 ID 重新取得端点。设备列表标记只是配置可用性，SSH 能否接通仍取决于两端在线、tailnet 策略、监听、SSH 登录及主机密钥。
4. **撤回**。关闭个人 Tailscale 后从设备文档删除 `tailscale`，解绑还会撤销 Connect 设备凭据。手机刷新后相应入口消失，陈旧列表发起的新连接查询也会失败。撤回同步记录并不修改用户的 tailnet 或 OpenSSH 权限，不负责关闭已经建立的个人 SSH 会话。

`tailscale` 字段示例，地址和域名均为示意，不能直接用于连接。

```json
{
  "ip": "100.101.102.103",
  "port": 2222,
  "magicDns": "desktop.example.ts.net"
}
```

| 信任边界 | 使用的数据 |
| --- | --- |
| 桌面向 Connect 控制面认证 | 设备 ID 与设备凭据。凭据作为 HTTPS 请求头使用，配置记录只存上述连接元数据。 |
| 手机向 Connect 控制面认证 | 非匿名的 NimoteCode 账户身份。按账号读绑定，跨账号无法查到设备的端点。 |
| tailnet 权限 | 由 Tailscale 管理账户、设备审批和访问策略。Tailscale 管理令牌和登录凭据留在 Tailscale 自己的认证边界内。 |
| OpenSSH 和 Host | SSH 用户名和私钥留在 SSH 认证流程。Host API 继续使用本机的 Host 凭据，仅从回环处理请求。 |

## 控制面部署与兼容

绑定设备同步需要部署支持该路由的控制面。在同步不可用时，用户仍可通过自己的 tailnet 使用普通 SSH，手动填写 IP 或 MagicDNS。

以下是手机选择「已绑定设备」路径所需的接口。自管控制面时，从当前已部署版本合入相关变更，再发布到和 NimoteCode 登录及设备绑定一致的 Firebase 项目。一般使用者可由服务维护者完成这部分。

| 接口 | 验证与行为 |
| --- | --- |
| `POST /devices/personal-tailscale` | 在已有 `nimoteConnect` HTTP 函数下，使用 `X-Nimote-Device-Credential` 和请求体 `deviceId`。缺省 `tailscale` 表示读取，`null` 表示清除，对象表示启用或更新。成功响应包含 `tailscale` 对象或 `null`。 |
| `listNimoteConnectDevices` | 已登录账号查询其绑定设备。保留历史字段，在支持个人 Tailscale 时加上可用性标记。 |
| `getNimoteConnectDeviceConnection` | 请求体含 `deviceId` 和 `transport: "personal-tailscale"` 时返回该设备的 `tailscale`。旧客户端省略 `transport` 时继续拿原来的 `tailcatMetadata` 响应。 |
| 既有设备登录、批准、解绑 | 继续复用原入口。把删除 `tailscale` 纳入解绑和账号级撤销行为，保留旧 Connect 注册与租约等接口。 |

桌面发行包的初始控制面来自[构建配置](../../config/control-plane-url.txt)。已绑定的桌面使用绑定中保存的 URL。切换到另一个部署时，请在目标环境重新批准设备绑定。

部署后可按以下顺序验收。

1. 在匹配的测试账号上完成绑定。桌面运行 `nimoteconn personal-tailscale status`，历史设备应得到已绑定状态但没有 Tailscale 配置。若返回 `unavailable`，检查实际 HTTP 函数及子路由是否部署。若请求超时，先验证该绑定环境的网络可达性。
2. 从桌面启用并读回 IP 与端口。用批准设备的手机账号刷新列表，再验证另一个账号无法读取该设备配置。
3. 在真实手机和电脑上，分别验证 IP 与已配置的 MagicDNS。SSH 建连后打开 Host 会话列表。
4. 关闭后刷新手机列表并尝试用旧列表发起新连接。重新启用后测试解绑，确认旧设备凭据无法继续同步。
5. 用匹配的客户端验证原 Connect 路由，单独记录公网直连和中继结果。
