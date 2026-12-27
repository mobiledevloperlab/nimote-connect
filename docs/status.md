# Nimote Connect 1.2.4 验收范围

[English](status.en.md) · [发布说明](releases/v1.2.4.md)

此版本固定使用 NimoteHost 2.5.3。发布构建支持 macOS、Linux 和 Windows 的 amd64 与 arm64 目标，Windows 提供 CLI 安装包。桌面包需要目标平台的构建环境。

- 从公开源码快照运行了 `make check`，覆盖文档链接、Go 模块校验、Go 测试和静态检查。
- Linux AMD64 CLI 与桌面包、Windows AMD64 CLI 和 macOS ARM64 CLI 通过本地打包与归档审计，覆盖两个程序、版本、目标平台、校验清单和许可证。
- Windows 与 macOS 的这次归档检查使用交叉构建。原生安装与升级、生产控制面、公网连通和真实移动客户端分别验收。

源代码和构建命令见 [发行包指南](commercial-bundle.zh-CN.md)。实际连接应在自己的部署中使用测试设备验收。[部署指南](../deploy/nimote-connect/README.md)
