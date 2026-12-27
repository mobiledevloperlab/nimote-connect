# Third-party notices

[简体中文](#简体中文)

## Tailcat

The vendored transport starts from Tailcat `v0.3.0` with local changes for targeted peer
revocation, authenticated region discovery and live DERP route updates. See
`internal/thirdparty/tailcat/README.md` and its `LICENSE`. The separate Tailcat Go module is
pinned in `go.mod` and its license is included with distributions that link it.

Copyright (c) 2020 Tailscale Inc & contributors.

## Tailscale UDP relay

The relay server in `internal/thirdparty/udprelay` comes from `tailscale.com` v1.104.7,
`net/udprelay`. The component's LICENSE is retained alongside the source, and its
UPSTREAM.md records the local changes. It shares the BSD-3-Clause text reproduced below.
Include this notice when distributing the standalone UDP relay binary.

## NimoteHost and release dependencies

NimoteHost Community is pinned by Go module version and source revision. Its Apache-2.0
license and NOTICE accompany the bundled Host. The bundle also includes the Go and linked
module license files in `licenses/` and, for desktop bundles, the GUI dependency inventory
and associated license files under `host/`.

## Tailcat and vendored UDP relay BSD-3-Clause license

BSD 3-Clause License

Copyright (c) 2020 Tailscale Inc & contributors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

1. Redistributions of source code must retain the above copyright notice, this
   list of conditions and the following disclaimer.

2. Redistributions in binary form must reproduce the above copyright notice,
   this list of conditions and the following disclaimer in the documentation
   and/or other materials provided with the distribution.

3. Neither the name of the copyright holder nor the names of its
   contributors may be used to endorse or promote products derived from
   this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.

## 简体中文

- vendored Tailcat 源自 `v0.3.0`。组件说明及原始 BSD-3-Clause 许可证位于 `internal/thirdparty/tailcat/`。独立链接的 Tailcat Go 模块版本在 `go.mod` 中固定。
- UDP relay 源自 Tailscale `v1.104.7` 的 `net/udprelay`。原始许可证与修改记录位于 `internal/thirdparty/udprelay/`。独立分发 UDP relay 时一并提供本声明。
- 安装包里的 NimoteHost 源码版本已固定。Host 自身的 Apache-2.0 许可和版权声明随包分发，Go 与链接依赖的许可在 `licenses/`，桌面组件的依赖清单和许可证在 `host/` 下。

上方 BSD-3-Clause 原文及各组件随附的许可证适用于相应组件。
