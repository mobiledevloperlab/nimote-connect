# Nimote Connect Phase 1 人工验收指南

本文用于验收独立 Tailcat PoC，不涉及 NimoteCode App、账号绑定或 daemon。
验收必须由两台真实机器完成：远端机运行系统 OpenSSH 和 PoC server，客户端
运行 PoC forward 和系统 SSH client。

## 1. 验收目标

确认下面的真实链路可用：

```text
客户端 SSH
→ 127.0.0.1:<随机端口>
→ Tailcat tunnel
→ 远端机
→ 127.0.0.1:22
→ 系统 OpenSSH
```

必须分别测试：

1. 两台机器连接同一个局域网。
2. 两台机器连接不同公网，例如远端机使用家庭 Wi-Fi，客户端使用手机热点。

跨公网场景必须至少完成一次真实 SSH 认证登录。每个场景都要记录 PoC 输出的
`ROUTE` 是 `Direct/P2P` 还是 `DERP`。

## 2. 安全注意事项

- `TAILCAT_ADDR` 是临时连接秘密，只能通过可信私密渠道传给测试客户端。
- 不要把完整地址粘贴到聊天、工单、截图、测试报告或 Git 仓库。
- 不要传输 SSH 密码、私钥或 Firebase token。
- 不要运行 Tailcat `no-auth-ssh`；本测试只使用远端系统 OpenSSH。
- PoC server 固定只映射远端 `127.0.0.1:22`，不要增加其他端口。
- 首次 SSH 连接时必须人工核对远端主机密钥指纹。

## 3. 测试准备

两台机器都需要：

- macOS 或 Linux。
- Go 1.27.4 或更高版本。
- 一份相同提交的 `nimote-connect` 仓库。
- 能访问 Tailcat 使用的公共 DERP/bootstrap 服务。

确认仓库提交：

```bash
git switch feature/nimote-connect-phase-1
git rev-parse --short HEAD
git merge-base --is-ancestor a64f39f HEAD
```

最后一条命令必须以状态码 0 结束，表示当前版本包含下面的 Phase 1 PoC 基线：

```text
a64f39f
```

在两台机器上构建：

```bash
go build -o bin/nimote-connect-poc ./tools/nimote-connect-poc
```

在任意一台开发机上先执行自动化基线：

```bash
go build ./...
go test ./...
go test -race ./tools/nimote-connect-poc/...
```

三条命令都必须成功。

## 4. 检查远端系统 OpenSSH

在远端机确认 SSH 服务监听 `127.0.0.1:22` 或 `*:22`。

Linux 可检查：

```bash
systemctl status ssh || systemctl status sshd
ss -ltn | grep ':22 '
```

macOS 可检查：

```bash
sudo systemsetup -getremotelogin
lsof -nP -iTCP:22 -sTCP:LISTEN
```

如果 SSH 服务未启用，请由机器管理员按操作系统标准方式启用。PoC 不会自动
修改 SSH 配置。

使用计划用于验收的 SSH 用户和密钥，先在远端机本地验证：

```bash
ssh -p 22 <SSH_USER>@127.0.0.1
```

本地 SSH 登录失败时不要继续，先修复系统 OpenSSH 或 SSH 凭据。不要把 SSH
认证失败误判为 Tailcat 网络失败。

记录远端主机密钥指纹，并通过独立可信渠道提供给客户端测试人员：

```bash
ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
```

## 5. 场景一：同一局域网

### 5.1 启动远端 server

在远端机仓库根目录执行：

```bash
./bin/nimote-connect-poc serve
```

进程会输出：

```text
TAILCAT_ADDR=<临时地址>
```

保持进程运行，通过可信私密渠道把地址传给客户端。测试记录中只写“地址已安全
传递”，不要保存地址原文。

### 5.2 启动客户端 forward

在客户端仓库根目录执行：

```bash
./bin/nimote-connect-poc forward '<TAILCAT_ADDR>'
```

期望看到类似输出：

```text
LOCAL_ADDR=127.0.0.1:49152
ROUTE=Direct/P2P
```

也可能显示 `ROUTE=DERP (<region>)`。记录路由类型和 region，但不要记录完整
Tailcat 地址或公网 IP。

### 5.3 通过随机端口登录 SSH

从 `LOCAL_ADDR` 读取实际端口。假设端口为 `49152`：

```bash
ssh -o HostKeyAlias=nimote-connect-poc-remote \
  -p 49152 <SSH_USER>@127.0.0.1
```

首次连接时，将 SSH 显示的主机密钥指纹与第 4 节记录的远端指纹进行人工核对。
指纹不一致必须立即终止。

登录成功后执行无破坏性的确认命令：

```bash
printf 'NIMOTE_CONNECT_PHASE1_OK\n'
uname -s
exit
```

验收只记录“SSH 认证及命令执行 PASS”，不要记录用户目录内容或其他终端数据。

### 5.4 检查断开与资源释放

在客户端按 `Ctrl+C` 停止 forward。确认原来的随机端口无法再次建立 SSH：

```bash
ssh -o BatchMode=yes -o ConnectTimeout=3 \
  -o HostKeyAlias=nimote-connect-poc-remote \
  -p 49152 <SSH_USER>@127.0.0.1 true
```

该命令应快速失败，不能继续连入远端。然后在远端机按 `Ctrl+C` 停止 server。

同一局域网场景满足以下全部条件才算 PASS：

- forward 获得 `127.0.0.1:<随机端口>`。
- SSH 主机密钥指纹正确。
- SSH 认证登录和确认命令成功。
- 已记录 Direct/P2P 或 DERP。
- forward 停止后本地端口失效。

## 6. 场景二：不同公网网络

1. 保持远端机连接家庭/公司 Wi-Fi。
2. 让客户端断开该局域网，改用手机热点、蜂窝共享或另一处独立网络。
3. 确认两台机器不再处于同一 NAT/局域网。
4. 重新执行第 5.1 至 5.4 节；必须生成新的临时 `TAILCAT_ADDR`。
5. 完成一次真实 SSH 主机密钥核验和认证登录。
6. 记录 `ROUTE=Direct/P2P` 或 `ROUTE=DERP (<region>)`。

不得用同一台机器的两个进程替代跨公网测试。跨公网 SSH 未成功时，Phase 1
不能标记为 PASS。

## 7. 失败定位

### `invalid Tailcat address`

地址不完整、被换行截断或不是当前 server 生成的地址。重新启动 server 并通过
安全渠道传递新地址，不要把地址贴进公开日志。

### `connect to Tailcat server: context deadline exceeded`

检查两端互联网访问、系统时间、代理和防火墙。确认 server 仍在运行，然后用新
地址重试。不要直接放开远端公网 22 端口。

### forward 已启动，但 SSH 显示 connection closed/refused

优先回到第 4 节确认远端 `127.0.0.1:22`。这通常表示 Tailcat 已到达远端，但
系统 OpenSSH 没有监听或拒绝连接。

### SSH 显示 `Permission denied`

这是 SSH 用户、密钥或密码问题，不是 Tailcat 账号绑定问题。使用能在远端本地
成功登录的同一套 SSH 凭据重试。

### route probe unavailable

记录完整错误类别但删除地址、token 和 IP。SSH 链路可能仍可测试；如果 SSH
成功但无法识别路线，该场景仍需标记为待复核，不能直接写 PASS。

## 8. 验收记录模板

不要填写 Tailcat 地址、SSH 用户名、密码、私钥路径或公网 IP。

```text
Nimote Connect Phase 1 人工验收

当前提交（git rev-parse --short HEAD）：
Phase 1 PoC 基线：a64f39f
日期/时区：
远端系统与版本：
客户端系统与版本：

自动化测试：PASS / FAIL

同一局域网：
- SSH 本地预检：PASS / FAIL
- Tailcat forward：PASS / FAIL
- SSH 主机密钥核验：PASS / FAIL
- SSH 认证及命令执行：PASS / FAIL
- Route：Direct/P2P / DERP(region) / UNKNOWN
- 断开后端口释放：PASS / FAIL

不同公网：
- 两端网络已确认独立：YES / NO
- Tailcat forward：PASS / FAIL
- SSH 主机密钥核验：PASS / FAIL
- SSH 认证及命令执行：PASS / FAIL
- Route：Direct/P2P / DERP(region) / UNKNOWN
- 断开后端口释放：PASS / FAIL

是否记录或泄露敏感信息：NO / YES
最终结果：PASS / FAIL
失败说明（必须脱敏）：
```

## 9. Phase 1 PASS 判定

只有以下条件全部成立才能标记 Phase 1 PASS：

- 自动化 build、test 和 race test 通过。
- 同一局域网的真实 OpenSSH 链路通过。
- 不同公网的真实 OpenSSH 链路通过。
- 至少一次跨公网 SSH 认证登录成功。
- 两个场景都记录了 Direct/P2P 或 DERP。
- 停止 forward 后随机端口释放。
- 全程未使用 `no-auth-ssh`，未泄露任何连接或 SSH 秘密。

完成记录后停止。不要执行 Phase 2。
