# 构建与发布

[公开仓库首页](../../README.md) · [构建与打包](../commercial-bundle.zh-CN.md)

## 自动构建

将源码、依赖或构建配置推送到默认分支后，**Build and test** 运行测试并构建 macOS、Linux 和 Windows 的 amd64 / arm64 安装包。所有平台均提供 CLI 与桌面包；Windows 使用 ZIP 包。在 Actions 对应运行的 **Artifacts** 下载制品和校验值。

只改文档时，**Check documentation** 校验链接，构建工作流不会触发。默认分支构建直接使用 `internal/buildinfo/release-version.txt` 中的版本。其他分支和拉取请求的制品带 `-ci.<运行号>` 后缀。候选版可从默认分支手动运行 **Build and test** 并输入 `release_version`，例如 `1.2.4-rc.1`。

官方构建使用 [DERP 发布配置](../../config/derp-release.json) 中的控制面地址、签名地图地址和验签公钥。生产签名私钥、准入密钥及服务凭据由部署方保管。

## 发布要求（包括由 AI 执行的发布）

每次发布前必须满足以下要求；`make check` 和发布工作流会拒绝不符合要求的发布。

- `internal/buildinfo/release-version.txt` 必须是本次稳定版本号；发布稳定版或 RC/Beta 时，版本的基础部分必须与构建提交中的 `release-version.txt` 一致。
- 同步更新 [Host 版本](../../config/host-release-version.txt)、[Host 源码提交](../../config/host-source-revision.txt) 和 `go.mod`/`go.sum` 中的 `nimotehost` 模块固定版本，并运行 `scripts/check-host-pin.sh`。
- 在 `docs/releases/v<版本>.md` 写入该版本的中英文发布说明，标题包含 `Nimote Connect v<版本>`。缺少或为空的说明文件会被发布脚本拒绝。
- 同步更新 `README.md`、`README.zh-CN.md`、`docs/status.md`、`docs/status.en.md` 和 `docs/README*.md` 中的版本、Host 固定版本与发布说明链接；`make check` 会校验这些内容一致。
- 只从默认分支成功的 **Build and test** 运行发布；稳定正式版需要勾选 **Set this stable release as Latest**，Beta 和 RC 只能作为预发行版发布。

## 手动发布及设置 Latest

1. 审查成功构建的制品和目标平台验收结果，确认上述版本、Host 固定版本和发布说明已经提交并随构建通过检查。
2. 从默认分支手动运行 **Publish build as a release**。填写 **Build run ID** 和制品的 **Release version**。工作流核对来源、版本、发布说明、各平台文件和 SHA-256，再为对应提交创建 GitHub Release。
3. 只有在要把该正式版设为 Latest 时，才勾选 **Set this stable release as Latest**。默认保留当前 Latest。Beta 和 RC 发布为预发行版。

## 发布后必须验证客户端可见版本

已安装的 NimoteCode 客户端和官网下载页读取 `https://nimotecode.com/downloads/nimote-connect/releases.json` 静态发行清单，而不是每次直接查询 GitHub。仅创建 GitHub Release 不会让旧客户端看到新版本。

1. 发布稳定版后，确认官网清单已经包含新版本、六个 CLI 目标和六个桌面目标：
   ```sh
   curl -fsSL https://nimotecode.com/downloads/nimote-connect/releases.json | \
     python3 -c 'import json,sys; d=json.load(sys.stdin); p=[x for x in d["packages"] if x["version"]==sys.argv[1]]; print(sorted({(x["packageType"], x["os"] + "-" + x["arch"]) for x in p}))' 1.2.4
   ```
2. 官网发布工作流会接收 `nimote-connect-release` 事件并定时每 15 分钟刷新清单；如在发布仓库的 Actions secrets 中配置 `NIMOTE_SITE_DISPATCH_TOKEN`（对官网仓库有写权限的令牌），会在创建稳定版 Release 后立即触发。也可以在官网仓库手动运行 **Deploy NimoteCode-OFFICAL SITE to Pages** 立即刷新。
3. 在 `https://nimotecode.com/downloads/nimote-connect/releases.json` 确认出现新版本之前，不得认为发布已经对用户完成。还要在客户端确认更新提示/设备版本显示为预期版本；如设备列表仍显示旧值，启用公网连接并刷新设备列表使 Connect 重新注册。

历史版本的安装包继续从 [GitHub Releases](https://github.com/mobiledevloperlab/nimote-connect/releases) 下载。当前分支的 `release/` 只保留历史发布说明，平台二进制由 Actions 构建和分发。
