# 构建和校验 Nimote Connect 发行包

[English](commercial-bundle.md)

安装包为同一个系统用户安装 Connect 和 NimoteHost。Host 源码从 `go.mod` 和 `config/host-source-revision.txt` 固定的公开版本取得。Connect 随附的 Host 增加 GitHub Issue 编排。

## 构建

需要 Go 1.27.4 和 Python 3。构建 macOS 发布版前运行 `go install mvdan.cc/garble@v0.18.0`。桌面包需要目标平台的图形构建环境。Linux 桌面构建还需要 C 编译器、Mesa GL、X.Org、Wayland 和 xkbcommon 开发包；Windows 桌面构建使用 MSYS2 MinGW-w64（amd64）或 clangarm64（arm64）工具链。

在仓库根目录执行：

```sh
./scripts/check-host-pin.sh .host-source
version="$(cat internal/buildinfo/release-version.txt)"
./scripts/build.sh all --version "$version"
./scripts/package-user-bundle.sh --host-source .host-source \
  --binary dist/darwin-arm64/nimote-connect-darwin-arm64 \
  --version "$version" --os darwin --arch arm64
```

以上打包命令以 macOS ARM64 桌面包为例。用 `--cli-only` 构建无桌面的包。Windows 的 CLI 与桌面包均发布 ZIP 包和使用 PowerShell 安装器。打包前确保 Connect 二进制与所选系统、架构和版本一致。

推送到默认分支后，Actions 会构建源码中记录的版本。验收后可通过[手动发布工作流](release/README.md)选择构建和版本，并决定是否将该正式版设为 Latest。

## 校验

```sh
make check
python3 scripts/audit-release.py --require-connect-license \
  "dist/nimote-connect-commercial-$version-darwin-arm64.tar.gz"
```

归档包含 Connect 的 `LICENSE`、`NOTICE`、第三方声明、Host 及依赖许可证、构建清单和校验值。发布标签、归档文件名和二进制版本应使用同一版本。官方 CLI 制品可通过 `./release-all.sh [输出目录]` 暂存，该脚本使用官方 DERP 构建配置。输出目录也可通过 `NIMOTE_RELEASE_DIR` 设置，默认使用仓库下的 `dist/release/`。

## 安装、升级与连接

安装、升级、回退和卸载步骤见 [用户手册](guides/user-guide.md)。以原安装用户升级可沿用既有绑定和 Host 数据。Host 存在活动任务时，等待任务结束再升级。

用 `nimoteconn doctor` 和 `nimoteconn host status` 分别检查本机 Connect 与 Host。公网启用后，在测试客户端核对 SSH 主机指纹并打开实际 Host 会话。自管控制面和中继见 [部署指南](../deploy/nimote-connect/README.md)。
