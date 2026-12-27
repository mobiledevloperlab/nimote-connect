# Nimote Connect

[English](README.md)

Nimote Connect 为 macOS、Linux 和 Windows 提供两个按用户运行的服务及 CLI 与桌面包。Connect 负责设备绑定和可选的公网连接。随附的 Host 复用 [NimoteHost Community](https://github.com/mobiledevloperlab/nimotehost) 核心，并加入 GitHub Issue 编排。已有 SSH 和用户自有 Tailscale 连接可以继续使用 Host RPC。

当前源码版本为 **Nimote Connect 1.2.4**，固定使用 NimoteHost 2.5.3。详见 [发布说明](docs/releases/v1.2.4.md) 和 [验收范围](docs/status.md)。

- [文档索引](docs/README.md) · [架构](docs/architecture/current-architecture.md)
- [安装与使用](docs/guides/user-guide.md) · [构建与打包](docs/commercial-bundle.zh-CN.md) · [部署](deploy/nimote-connect/README.md)
- [贡献指南](CONTRIBUTING.md#简体中文) · [安全问题报告](SECURITY.md#简体中文)

## 构建 CLI

在仓库根目录执行以下命令，为 macOS、Linux 和 Windows 构建 amd64 和 arm64 的 Connect 与 Host CLI。各平台的二进制和构建清单位于 `dist/<os>-<arch>/`。

```sh
./scripts/build.sh all --version "$(cat internal/buildinfo/release-version.txt)"
```

构建 macOS 发布版前，运行 `go install mvdan.cc/garble@v0.18.0`。去掉 `all` 可只构建当前平台。日常开发可运行 `make build` 和 `make check`。

运行 `make build CONNECT_BUILD_FLAGS=--development` 可生成不预设登录地址的开发版。自管部署可用 `./scripts/build.sh --control-plane-url https://connect.example.org/nimoteConnect` 指定控制面，并在使用公网传输时提供对应的 DERP 地图。设备配对和公网传输需要兼容的控制面。NimoteCode 客户端及其托管控制面属于独立项目。

## 连接

安装桌面包后，macOS 和 Linux 运行 `nimoteconn gui --connect`，Windows 运行 `nimoteconn.exe gui --connect` 选择连接方式。已有 SSH 可在绑定前使用。绑定后可在「连接」页启用公网连接，也可运行 `nimoteconn remote-access enable`。公网连接默认关闭。macOS 需要启用「远程登录」，Linux 和 Windows 需要启动本机 OpenSSH 服务。

```sh
nimoteconn doctor
nimoteconn remote-access status
nimoteconn remote-access enable
nimoteconn remote-access disable
```

注册后，请在客户端核对 SSH 主机指纹并打开 Host 会话。自管中继的配置和验收见 [DERP 部署](deploy/nimote-connect/README.md)。

## 许可证

Nimote Connect 源码采用 [Apache-2.0](LICENSE)。第三方组件保留各自的许可和署名。参见 [版权声明](NOTICE) 和 [第三方许可声明](THIRD_PARTY_NOTICES.md#简体中文)。
