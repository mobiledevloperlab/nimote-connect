# 构建与发布

[公开仓库首页](../../README.md) · [构建与打包](../commercial-bundle.zh-CN.md)

## 自动构建

将源码、依赖或构建配置推送到默认分支后，**Build and test** 运行测试并构建 macOS、Linux 和 Windows 的 amd64 / arm64 安装包。macOS 和 Linux 提供 CLI 与桌面包，Windows 提供 CLI 包。在 Actions 对应运行的 **Artifacts** 下载制品和校验值。

只改文档时，**Check documentation** 校验链接，构建工作流不会触发。默认分支构建直接使用 `internal/buildinfo/release-version.txt` 中的版本。其他分支和拉取请求的制品带 `-ci.<运行号>` 后缀。候选版可从默认分支手动运行 **Build and test** 并输入 `release_version`，例如 `1.2.4-rc.1`。

官方构建使用 [DERP 发布配置](../../config/derp-release.json) 中的控制面地址、签名地图地址和验签公钥。生产签名私钥、准入密钥及服务凭据由部署方保管。

## 手动发布及设置 Latest

1. 审查成功构建的制品和目标平台验收结果。版本说明放在 `docs/releases/v<版本>.md`。
2. 从默认分支手动运行 **Publish build as a release**。填写 **Build run ID** 和制品的 **Release version**。工作流核对来源、版本、各平台文件和 SHA-256，再为对应提交创建 GitHub Release。
3. 只有在要把该正式版设为 Latest 时，才勾选 **Set this stable release as Latest**。默认保留当前 Latest。Beta 和 RC 发布为预发行版。

历史版本的安装包继续从 [GitHub Releases](https://github.com/mobiledevloperlab/nimote-connect/releases) 下载。当前分支的 `release/` 只保留历史发布说明，平台二进制由 Actions 构建和分发。
