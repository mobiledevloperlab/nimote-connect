# 部署 Nimote Connect 与 DERP

[English](README.en.md)

本仓库提供桌面端 Connect、准入适配器和 UDP relay 源码。设备配对、注册和授权需要兼容的 HTTPS 控制面及客户端，由部署方提供。先在隔离测试环境中验证，再向用户发布配置。

## 配置控制面与地图

在仓库根目录构建指向自管控制面的 CLI：

```sh
./scripts/build.sh --control-plane-url https://connect.example.org/nimoteConnect
```

启用公网传输时，在 Connect 后台服务环境设置 `NIMOTE_CONNECT_DERP_MAP_FILE`，指向该部署的 DERP 地图。未设置时，Connect 查找用户状态目录下的 `derp-map.json`。内置地图仅用于匹配的默认控制面。可以参考[随包地图的结构](../../config/derp-map.json)，换成自己运营的区域与节点。每区至少有一个可中继节点，节点名须全图唯一，文件上限为 1 MiB。

用同目录临时文件和原子重命名更新地图。Connect 会在运行中重新读图。更改服务环境后重启服务。发布前保留一份已验证的地图供回退。

## 配置准入适配器

在运行 DERP 的主机上，把适配器绑定到回环地址。环境变量 `NIMOTE_DERP_ADMISSION_URL` 指向部署方的 HTTPS 准入服务。将 `NIMOTE_DERP_ADMISSION_SECRET` 通过私有配置同时提供给适配器和准入服务。`NIMOTE_DERP_ADMISSION_LISTEN` 默认为 `127.0.0.1:8317`。使用仅服务账号可读的配置或凭据管理工具注入密钥。

加载环境后可运行 `go run ./cmd/nimote-derp-admission` 验证本地启动。配置 DERP 通过回环访问适配器。将准入密钥、地图签名私钥和设备凭据留在部署环境。地图验签公钥可随客户端分发。

## 验证与回退

1. 在测试控制面绑定测试设备。确认 OpenSSH 可用，核对主机指纹，再启用公网连接。
2. 分别验证直连与 DERP，并测试授权撤销和准入后端不可用时的行为。上线状态只说明控制面注册，SSH 会话才能验证连接。
3. 用完整地图覆盖所有测试区域。移除测试区域或暂停测试中继后，确认设备能重新选区并连接。回退时恢复上一份有效地图，再验证设备注册及新的 SSH 连接。

提交公开问题前，请脱敏测试记录和诊断。[安全问题报告](../../SECURITY.md#简体中文)
