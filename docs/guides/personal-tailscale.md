# 用自己的 Tailscale 从手机连接 NimoteConn

[English](personal-tailscale.en.md)

这份教程以 macOS 上的 NimoteConn GUI 为主，也记录 Linux 和 Windows 的适用范围。配置完成后，NimoteCode 通过你的 tailnet 访问电脑上的 OpenSSH，再通过同一个 SSH 连接读取 Host 会话和执行已有的 Host 操作。[架构与控制面部署说明](../architecture/personal-tailscale.md)

## 先确认能用哪种连接方式

| 方式 | 适用情况 | 需要准备 |
| --- | --- | --- |
| **已绑定设备 → 通过 Tailscale 连接** | 希望在 NimoteCode 中选电脑，自动取得 SSH 地址和端口 | 支持个人 Tailscale 同步的控制面、匹配的桌面包和 NimoteCode，以及可用的 tailnet 和 OpenSSH |
| **新的远程连接 → 直接 SSH** | 控制面暂不可用、手机版本尚无绑定入口，或先单独验收网络 | 在手机中手填电脑的 Tailscale IP、SSH 端口和用户名。可通过 SSH 访问同一台电脑的 Host |

如果控制面或客户端未提供绑定设备同步，可在 NimoteCode 中新建普通 SSH 连接，手动填写电脑的 Tailscale IP 或 MagicDNS 和 SSH 端口。

首次安装桌面时，按[商业包中文手册](user-guide.md)安装包含 GUI 的制品。已有这台 Mac 上的安装可直接开始第 1 节。

## 1. 让电脑和手机加入同一个 tailnet

1. 在 Mac 安装或打开 Tailscale，按应用指引完成登录并连接。若组织启用了设备审批，在 Tailscale 管理台批准电脑和手机。
2. 在 iOS 或 Android 安装 Tailscale，登录同一个 tailnet，允许系统创建 VPN 配置，并打开连接。若账号可访问多个 tailnet，在两端核对当前选中的网络。
3. 在电脑终端查看自己的 Tailscale 地址。把显示的 IP 记为后续的 SSH 主机地址。手机连接时也保持 Tailscale 开启。

```sh
tailscale status
tailscale ip -4
tailscale ip -6
```

macOS 上如果终端找不到 `tailscale`，可用 Tailscale 设置中的 CLI 集成。对安装在 `/Applications` 的 App Store 版本，可从终端用应用内的可执行文件。NimoteConn 向导也会查找常见的 CLI 安装位置。[macOS 安装](https://tailscale.com/docs/install/mac) · [官方 CLI](https://tailscale.com/docs/reference/tailscale-cli) · [iOS 安装](https://tailscale.com/docs/install/ios) · [Android 安装](https://tailscale.com/docs/install/android)

```sh
/Applications/Tailscale.app/Contents/MacOS/Tailscale status
```

## 2. 在电脑上准备 OpenSSH 和 Host

### macOS

打开「系统设置 → 通用 → 共享 → 远程登录」。打开远程登录，在详情里选择允许登录的用户。要使用你现有的 Host 会话，通常选择安装并运行 NimoteConn 的同一个 macOS 用户。终端运行 `whoami` 可查看该账户的短用户名。SSH 端口通常为 22，以实际监听为准。[Apple 远程登录说明](https://support.apple.com/guide/mac-help/allow-a-remote-computer-to-access-your-mac-mchlp1066/mac)

```sh
whoami
sudo lsof -nP -iTCP:22 -sTCP:LISTEN
nimoteconn status
nimoteconn host deploy health
```

如果你使用自定义端口，把上面监听检查里的 `22` 换成实际端口。SSH 用户名使用电脑的系统账户。沿用该账户现有的认证方式。使用密钥时，将**公钥**授权给电脑上的相应账户，私钥保存在手机端的 SSH 凭据存储。Host 默认监听 `127.0.0.1:47831`，该端口用于本机 RPC。手机的 SSH 连接表单填写的是 OpenSSH 端口。

### Linux

安装并启用 Tailscale 和发行版的 OpenSSH Server。桌面包需要图形用户会话，安装器使用 systemd 用户服务。若机器只有 CLI，可以通过 `nimoteconn personal-tailscale detect` 查看检测结果，或先用手机直接 SSH 验收。[Tailscale 的 Linux 安装](https://tailscale.com/docs/install/linux) · [Ubuntu OpenSSH Server](https://ubuntu.com/server/docs/how-to/security/openssh-server/)

```sh
sudo ss -ltnp
sudo /usr/sbin/sshd -t
sudo /usr/sbin/sshd -T | awk '$1 == "port" || $1 == "listenaddress"'
```

若发行版通过 systemd socket activation 管理 SSH，用 `systemctl status ssh.socket` 或发行版对应的单元检查实际监听配置，再按该发行版的方式修改并应用。上面的 `sshd -T` 读取的是 OpenSSH 有效配置，实际监听仍以系统套接字和第二台设备建立 SSH 连接的结果为准。

### Windows

Windows 可安装 Tailscale 与 OpenSSH Server，并用第二台 tailnet 设备验证 SSH。Windows 提供 CLI 与桌面安装包。若部署支持绑定设备同步，可通过 GUI 或 CLI 配置，也可先走直接 SSH 检查 Host。[Tailscale 的 Windows 安装](https://tailscale.com/docs/install/windows) · [Microsoft OpenSSH Server](https://learn.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse)

```powershell
Get-Service sshd
Get-NetTCPConnection -State Listen -LocalPort 22
```

### SSH 仅监听回环时

若实际只有 `127.0.0.1:22` 或 `[::1]:22`，第二台设备无法通过电脑的 Tailscale IP 访问该监听器。用系统支持的方法配置 OpenSSH，使它监听所选的 Tailscale 地址或覆盖该地址的监听套接字。普通 `sshd` 管理监听时可参考 `ListenAddress`。若由系统服务管理器创建监听套接字，应检查该服务配置。保留一次可用的本地登录，应用配置前验证语法，应用后从第二台 tailnet 设备复测。Host API 继续监听回环，路由器也无需为这条路径做 SSH 端口转发。[OpenSSH ListenAddress](https://man.openbsd.org/sshd_config#ListenAddress)

如果 tailnet 使用自定义 grants 或 ACL，允许你的手机身份或设备访问这台电脑的**实际 SSH TCP 端口**，并确认操作系统防火墙允许对应流量。修改前检查已有规则，尤其是更宽的规则是否已允许额外来源。当前路径使用系统 OpenSSH 的账号和主机密钥。Tailscale 产品中的 **Tailscale SSH** 有独立的认证策略，启用后可接管 tailnet 上对 TCP 22 的访问。用普通 OpenSSH 配置时保持这项接管关闭，或确认你填的是由 OpenSSH 提供的端口。[Tailscale 访问控制](https://tailscale.com/docs/features/access-control) · [Grants 语法](https://tailscale.com/docs/reference/syntax/grants) · [Tailscale SSH](https://tailscale.com/docs/features/tailscale-ssh)

自管 tailnet 时，可在现有 `grants` 数组加一条针对该主机和端口的规则。下面是一个规则项。把示例账号、地址和端口替换成实际值。按账号授权通常会覆盖该账号名下的多台设备。只允许指定设备时，以该 tailnet 的设备选择器设计规则。保留现有策略并用管理台验证修改。[Grants 语法](https://tailscale.com/docs/reference/syntax/grants)

```json
{
  "src": ["owner@example.com"],
  "dst": ["100.101.102.103"],
  "ip": ["tcp:2222"]
}
```

## 3. 在 NimoteConn 里绑定并发布连接

1. 在电脑打开 `~/Applications/NimoteConn.app`，进入「连接」。已经显示「此电脑已绑定」时，可跳过输入绑定码。
2. 电脑点「绑定设备」。在匹配版本的 NimoteCode 中打开「远程 · SSH → 已绑定设备」，登录 NimoteCode 账户并点「输入绑定码」，输入桌面当前显示的一次性代码。回到桌面确认已经绑定。首次绑定也可用 `nimoteconn login`。
3. 在桌面的「连接 → 使用我的 Tailscale」进入向导。确认地址属于这台电脑当前的 tailnet，核对 SSH 端口。只有一个可用地址时会直接显示该地址。存在多个地址时可选择 IPv4 或 IPv6。找不到建议端口时填入实际端口。
4. 点击「为此设备启用」。已经启用时使用「更新连接」。看到同步成功后，在手机刷新「已绑定设备」。如果向导只确认了地址而无法从本机收到 SSH 握手，先完成下一节的第二台设备测试。

MagicDNS 可用时，向导会显示并同步完整域名。缺少 MagicDNS 时仍可用 IP 完成配置。地址或端口变化后，重新检测并手动更新。命令行可复查本机检测结果和云端状态。命令带端口和 IP 时，可专门检查拟发布的入口。[MagicDNS](https://tailscale.com/docs/features/magicdns)

```sh
nimoteconn personal-tailscale detect
nimoteconn personal-tailscale status
nimoteconn personal-tailscale detect 22 '<电脑的 Tailscale IP>'
```

`detect` 返回 `ready` 表示本机 Tailscale 已获得地址。监听结果为 `listening` 时，本机收到了所测地址和端口的 SSH 响应。`loopback` 表示检查到仅回环监听，`confirm` 表示无法自动选出唯一端口，`unverified` 表示指定入口的本机探测未确认。手机实际连接仍是最终验证。

### 无 GUI 时用 CLI 发布

商业 CLI 已安装且完成绑定时，可用下面的方式发布。先用 `status` 取得当前绑定的 `deviceId`，从 `detect` 复制 Tailscale IP、确认 SSH 端口。只有需要发布 MagicDNS 时才将 `MAGIC_DNS` 设为同次检测返回的完整域名。空字符串表示只同步 IP 和端口，也可用于清除旧域名。手工发布前先从第二台设备验证 SSH 端口。

```sh
nimoteconn personal-tailscale status
nimoteconn personal-tailscale detect

DEVICE_ID='<当前 status 返回的 deviceId>'
TAILSCALE_IP='<电脑的 Tailscale IP>'
SSH_PORT=22
MAGIC_DNS=''

nimoteconn personal-tailscale detect "$SSH_PORT" "$TAILSCALE_IP"
nimoteconn personal-tailscale enable "$DEVICE_ID" "$TAILSCALE_IP" "$SSH_PORT" "$MAGIC_DNS"
nimoteconn personal-tailscale status
```

`enable` 也用于更新。需要关闭这条连接时，运行 `nimoteconn personal-tailscale disable "$DEVICE_ID"`。这条命令删除云端连接配置。设备绑定和 SSH 权限按各自的入口管理。

## 4. 从手机连接并验收

1. 打开手机的 Tailscale 并确认连入正确的 tailnet。打开 NimoteCode 的「远程 · SSH → 已绑定设备」，刷新后选择电脑。
2. 在「连接方式」选「通过 Tailscale 连接」。如果出现「Tailscale 地址」选项，先用 **Tailscale IP**。已同步 MagicDNS、手机也能解析该域名时可改选 **MagicDNS**。设备同时提供普通 Connect 和 Tailscale 时，普通 Connect 可能是初始选项。
3. 输入第 2 节确认的 SSH 用户名，选择现有的 SSH 密钥或系统允许的其他认证方式。首次连接时，在电脑本地核对 SSH 主机指纹，再确认手机上的主机密钥。常规 OpenSSH 主机使用默认的 Ed25519 主机公钥文件时，可运行 `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`。使用自定义主机密钥时，以实际 `HostKey` 对应的**公钥**文件为准。
4. SSH 登录后，在同一连接中打开 Host 会话。至少完成一次会话列表读取，并确认列表属于该电脑。如果希望验证人在外面也能访问，可让手机切到蜂窝网络，保持 Tailscale 开启，再重新连接。[从其他 tailnet 设备连接服务](https://tailscale.com/docs/how-to/connect-to-devices)

如果手机暂时没有相应的绑定入口，或者控制面查询超时，可在 NimoteCode 选择「新的远程连接」，手填电脑的 Tailscale IP、SSH 端口及用户名，再按原来的 SSH 方法登录。这个方式用来验收 tailnet 与 Host，也可以日常使用。

在另一台已加入 tailnet 的电脑上，可分开验证链路、SSH 和 Host。先把以下变量替换成第 1、2 节的实际值。远程命令适用于 macOS/Linux 上由商业包安装的 Host。

```sh
TAILSCALE_IP='<电脑的 Tailscale IP>'
SSH_PORT=22
SSH_USER='<电脑上的 SSH 用户名>'

tailscale ping "$TAILSCALE_IP"
ssh -p "$SSH_PORT" "$SSH_USER@$TAILSCALE_IP"
ssh -p "$SSH_PORT" "$SSH_USER@$TAILSCALE_IP" '~/.local/bin/nimotehost deploy health'
```

`tailscale ping` 反映 tailnet 节点可达性及可能的连接类型，`ssh` 登录验证端口与 SSH 授权，最后一条命令验证同一远程账号能调用正在运行的 Host。先记录每一关结果，再根据失败层处理。

## 故障排查

| 看到的现象 | 下一步 |
| --- | --- |
| 显示未安装、待登录或 `stopped` | 打开电脑上的 Tailscale 完成安装、登录、审批或连接，再点「重新检测」。 |
| `detect` 显示 `ready`，但 `status` 超时 | 检查绑定控制面的出站 HTTPS、DNS 和网络，然后重试。等待期间可先用直接 SSH 验证 tailnet。 |
| 提示当前 Connect 服务尚未提供个人 Tailscale 同步，或 `status` 是 `unavailable` | 让控制面维护者按[部署说明](../architecture/personal-tailscale.md#控制面部署与兼容)检查同步路由。仅重装桌面应用无法添加服务端路由。 |
| `status` 是 `unbound` | 检查桌面本地绑定是否存在、是否仍有效，并确认手机登录的是批准该绑定的 NimoteCode 账户。若旧绑定已撤销，重新绑定。 |
| `port` 检测不明确或连接被拒绝 | 确认 OpenSSH 已启动、填的是 OpenSSH 端口并且监听覆盖选中的 Tailscale IP。仅回环时按第 2 节处理。 |
| `tailscale ping` 通，但 SSH 超时 | 检查目标 SSH TCP 端口的 grants/ACL、主机防火墙和监听地址。确认使用的是这台电脑发布的当前地址。 |
| 只有 MagicDNS 失败 | 在手机「Tailscale 地址」里切回 IP。若 IP 可用，检查 Tailnet 中的 MagicDNS 设置和手机的 Tailscale DNS。 |
| SSH 报认证失败或主机密钥不符 | 核对系统用户名、公钥授权与实际主机指纹。地址重用或重装后，只有在独立确认新指纹时才更新信任。 |
| SSH 能登录，Host 会话读不到 | 以 SSH 登录的同一个账号调用 Host 健康检查。核对 Host 是否在该用户会话运行、远程 CLI 路径是否正确，并检查 Host 版本和协议。 |

## 更新、关闭与撤销权限

- 修改 Tailscale 地址、选择的地址族或 SSH 端口后，在桌面重新检测并更新。手机每次发起新连接都会重新获取配置。连接失败时可以刷新设备列表后再发起。
- 在向导点「关闭」会清除设备绑定上保存的 Tailscale 路径。要整台电脑退出 NimoteCode 的绑定，用「连接 → 解绑设备」或 `nimoteconn logout`。
- Tailscale 和 OpenSSH 权限独立管理。要真正收回网络和账号访问权限，在 tailnet 撤销手机或收回规则，同时按需要撤销 SSH 公钥或系统账户权限。通过手填 IP 发起的直接 SSH 和已建立的连接遵循各自的网络与 SSH 规则。
