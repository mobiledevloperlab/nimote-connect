# 构建与打包脚本

从仓库根目录运行。完整命令、部署要求和验收结果见[商业包手册](../docs/commercial-bundle.md)。

| 脚本 | 用途 |
| --- | --- |
| check-local-host.sh | 使用相邻 NimoteHost 源码构建本地商业 Host，验证 ACP 历史、原 ID 续聊和拒绝路径。 |
| check-host-pin.sh | 从公开 Git 下载 Host 完整提交，并在全新 Go 模块缓存验证固定版本。 |
| check-host-compatibility.sh | 获取公开 Host 默认分支的最新提交，使用临时 Go 模块文件运行 Connect 测试，并验证桌面叠加层。 |
| build.sh | 构建 Connect 与商业 Host 的 CLI，并生成二进制构建清单。 |
| package-user-bundle.sh | 从固定 Host 源码和匹配的二进制生成归档、清单、许可证和 SHA-256。默认打包 GUI，--cli-only 生成 CLI 包。 |
| audit-release.py | 检查实际归档的文件覆盖、校验值、版本、平台、模块固定与许可证。 |
| probe-packaged-agents.py | 用隔离配置测试制品内 Host 启动已安装的原生 Agent。 |
| install.sh / install.ps1 | 随包分发，由正常用户运行，管理两项本地服务及升级回滚。 |

构建公开地址默认取自 [control-plane-url.txt](../config/control-plane-url.txt)。测试可用 --control-plane-url 指定对应的 HTTPS 地址。--development 创建没有内置地址的开发程序，打包器会拒绝该程序。目标 CLI 支持 Darwin、Linux 和 Windows 的 amd64、arm64。Windows 的 CLI 与桌面包均使用 ZIP：默认生成含桌面的商业包，加 `--cli-only` 生成纯 CLI 包。构建和打包版本须相同，二进制及其 .build.json 一起传递。

默认在 `dist/<os>-<arch>/` 生成 `nimote-connect-<os>-<arch>` 和 `nimotehost-<os>-<arch>`，Windows 可执行文件加 `.exe`。CLI 发布包使用 `nimote-connect-<version>-<os>-<arch>.tar.gz`，Windows 包使用 `.zip`；桌面发布包使用 `nimote-connect-commercial-<version>-<os>-<arch>.tar.gz`，Windows 同样使用 `.zip`。每个归档附带同名的 `.sha256` 校验文件。

升级商业包内的 Host 时，同步更新 [Host 版本](../config/host-release-version.txt)、[源码提交](../config/host-source-revision.txt) 和 Go 模块依赖。构建、打包和 CI 使用同一个 Host 版本生成与校验 `<host-version>+connect.<connect-version>`。

发布构建默认移除 Connect、商业 Host 和桌面程序的符号表及调试信息。CLI 排障构建可用 `./scripts/build.sh --debug-symbols --output dist/debug/nimote-connect` 保留两项 CLI 的符号和调试信息。开发构建也保留这些信息。

macOS 发布构建需要 `go install mvdan.cc/garble@v0.18.0`。Connect、商业 Host 和 NimoteConn 桌面程序用 Garble 混淆项目代码及字符串。打包器按 CLI 产物的构建模式编译桌面程序。构建清单记录相同编译选项下普通构建的依赖及最终混淆产物的 SHA-256。macOS CI 使用 `audit-release.py --require-obfuscated` 校验产物架构、归档清单和抽查的内部名称。要还原崩溃堆栈，保留与发布构建一致的源码、依赖、Go 和 Garble 版本及编译参数。默认使用 Garble 的确定性种子。

## 本地联调未发布的 Host

在 Linux 或 macOS 上运行 `make check-local-host`。需要 Python 3 和 Go。默认使用同级目录 `../nimotehost`，也可设置 `NIMOTE_HOST_SOURCE`。测试在临时目录中运行隔离的 Gemini、Kimi 和 DeepSeek 协议模拟进程，通过实际 Connect Host RPC 验证发现、历史回放、原 ID 恢复、会话复用、能力缺失和错误 ID。测试不会读取用户的 Agent 凭据或启动真实模型请求。

通过后生成 `bin/nimotehost-local`。临时 Go 模块文件只影响本地联调。发布构建仍使用 `go.mod` 和 `config/host-source-revision.txt` 指向的公开版本。发布新功能前须先发布 Host 提交，再同步更新模块版本、校验值和固定提交并运行 `scripts/check-host-pin.sh`。
