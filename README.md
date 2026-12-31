# fleet — 多主机快速管理工具

[![ci](https://github.com/wk1215/fleet/actions/workflows/ci.yml/badge.svg)](https://github.com/wk1215/fleet/actions/workflows/ci.yml)

一个极轻量的多服务器管理工具：每台主机跑一个 `fleetd` agent，笔记本上用 `fleet` 客户端查看在线状态、主机信息，一键 SSH 登录，并通过 agent 的 TLS 通道快速上传/下载文件。

- **单文件、零依赖**：服务端和客户端都是静态编译的 Go 二进制（约 7 MB，agent 运行内存 ~3 MB）
- **终端登录快**：复用系统 `ssh` + ControlMaster 连接复用，首次连接约 1 个 RTT，之后 **10ms 级** 进入 shell
- **查询快**：并发探测 + TLS 1.3 会话复用，局域网单机探测 < 5ms
- **AI Infra 友好**：显示精确系统版本（Ubuntu 24.04.5 / Windows 11 Pro 23H2 / Windows Server 2022）和 GPU 型号 + 显存，例如 `RTX 4090 (24 GB)`、`8× A100-SXM4-80GB (80 GB)`
- **跨平台**：agent 支持 Linux / Windows；客户端支持 Linux / macOS / Windows（TUI + CLI）
- **安全**：TLS 1.3 + 自签证书指纹固定（TOFU）+ 共享 token，文件接口限制在配置的根目录内

## 为什么是 Go

| 维度 | Go | Rust |
| --- | --- | --- |
| 交叉编译 Windows | `GOOS=windows go build` 一条命令 | 需要额外 target + mingw 链接器 |
| 标准库覆盖 | TLS 1.3、HTTP、并发、系统信息齐全 | 需拉 tokio / rustls / clap 等依赖 |
| 单文件体积 | 6–7 MB（`-s -w`） | 相近，但依赖链更长 |
| 开发/维护 | 简单直接，goroutine 天然适合并发探测 | 更安全，但本项目收益有限 |

SSH 层没有自己造轮子：直接调用系统 `ssh`，终端 resize、颜色、Windows ConPTY、端口转发、跳板机全部原生支持，同时用 ControlMaster 把二次连接压到 **10ms 级**。

## 架构

```
  笔记本 (fleet 客户端)                    家里 / 公司的主机
┌──────────────────────┐              ┌─────────────────────────┐
│ TUI / CLI            │   TLS 1.3    │ fleetd (agent)          │
│  ├─ 并发探测 /v1/info │ ───────────▶ │  ├─ /v1/info  主机信息   │
│  ├─ 文件传输 /v1/put │   token +    │  ├─ /v1/put   上传       │
│  └─ 系统 ssh ────────┼── pin ──────▶│  ├─ /v1/get   下载       │
└──────────────────────┘              │  └─ /v1/list  目录       │
        │                             │                         │
        └──────── ssh (22) ──────────▶│  sshd（系统自带）        │
                                      └─────────────────────────┘
```

- agent 默认监听 `0.0.0.0:7443`，一个端口同时承载信息查询和文件传输
- SSH 登录不经过 agent，直接连主机 `sshd`，所以 agent 挂了也不影响 SSH
- agent 以普通用户运行，文件根目录默认是该用户的 home；客户端路径被沙箱限制在根目录内（含符号链接逃逸检查）
- 以上是**直连模式**（客户端能访问 agent 的 IP:7443）。跨 NAT/跨网络时加一台公网 `fleet-relay`，见下文“跨网络：fleet-relay”

## 实测性能（本机 loopback，仅作量级参考）

| 操作 | 耗时 |
| --- | --- |
| 探测在线 + 拉取主机信息（首次） | ~3 ms |
| 探测（TLS 会话复用 + keep-alive） | 0.6–0.8 ms |
| SSH 首次连接（含 host key 接受） | 275 ms |
| SSH 复用连接（ControlMaster） | **11 ms** |
| 上传 / 下载 200 MB | ~0.2 s（约 1 GB/s，受磁盘和网络限制） |

公网场景主要由 RTT 决定：探测 ≈ 1–2 个 RTT，SSH 复用 ≈ 1 个 RTT。

## 快速开始

### 1. 构建

```bash
cd fleet
make build            # 本机二进制 -> bin/fleet, bin/fleetd
make dist             # Linux/macOS/Windows × amd64/arm64
```

需要 Go 1.26+（本机已安装在 `~/.local/go`）。产物全部静态链接，直接拷贝即可运行。

CI 在每次 push 到 `main` 时自动执行 `go vet` / `go test` 并交叉编译全部平台；打 `v*` tag 会自动创建 GitHub Release 并附上二进制和 `SHA256SUMS`。

### 2. 在每台被管理主机上安装 agent

**Linux（systemd，推荐）**

```bash
sudo ./scripts/install-agent.sh \
  --bin ./bin/fleetd-linux-amd64 \
  --user wk \
  --root /home/wk \
  --name home-nas
```

脚本会：安装到 `/usr/local/bin/fleetd` → 生成配置/token/证书到 `/etc/fleet/` → 注册并启动 `fleet-agent.service` → 打印 token、证书指纹和客户端添加命令。

无 sudo 的用户级安装：

```bash
./scripts/install-agent-user.sh --bin ./bin/fleetd-linux-amd64
loginctl enable-linger "$USER"    # 让服务在注销后继续运行
```

**Windows（管理员 PowerShell）**

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\install-agent.ps1 `
  -Bin .\bin\fleetd-windows-amd64.exe `
  -Root "C:\Users\me" `
  -Name office-pc
```

脚本会注册 `FleetAgent` 服务（LocalSystem，开机自启、失败自动重启）、添加防火墙规则，并把 Windows OpenSSH 默认 shell 设为 PowerShell，然后打印 token / 指纹。服务日志写入 `C:\ProgramData\fleet\fleetd.log`。

> 端口：默认 TCP 7443。云主机需在安全组放行；Linux 可用 `sudo ufw allow 7443/tcp`。
> 不想暴露公网时，可只监听 WireGuard/Tailscale 内网地址：`--listen 10.8.0.2:7443`。

### 3. 在笔记本上安装客户端

```bash
./scripts/install-client.sh --bin ./bin/fleet-linux-amd64   # Linux
# macOS:  --bin ./bin/fleet-darwin-arm64
```

Windows：

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\install-client.ps1 -Bin .\bin\fleet-windows-amd64.exe
```

### 4. 添加主机

```bash
fleet add --name home \
  --addr 192.168.1.10:7443 \
  --token <install-agent 打印的 token> \
  --user wk \
  --key ~/.ssh/id_ed25519 \
  --tags home,nas \
  --note "家里的 NAS"
```

首次添加会连接 agent 并固定证书指纹（TOFU）。想更严格可以显式指定：

```bash
fleet add ... --fingerprint sha256:xxxx
```

### 5. 使用

```bash
fleet            # 打开 TUI
fleet ls         # 表格列出所有主机状态
fleet ping home  # 在线状态 + 延迟
fleet ssh home   # 直接登录
fleet cp ./app.tar.gz home:~/app/     # 上传
fleet cp home:/var/log/syslog ./      # 下载
```

> SSH 免密：`fleet` 调用系统 ssh，请确保笔记本的公钥已加入目标主机的
> `~/.ssh/authorized_keys`（`ssh-copy-id wk@192.168.1.10`）。
> 没配免密也能用，只是首次会提示输入密码。
> Windows 主机请用 `install-agent.ps1` 安装，脚本会把 OpenSSH 默认 shell 设为 PowerShell；否则远程登录会进入 `cmd.exe`。

## 跨网络：fleet-relay（NAT 穿透）

直连模式要求客户端能访问 agent 的 `IP:7443`。如果公司主机和家里客户端都在各自 NAT 后面（电信/宽带没有公网 IP），互相不可达。`fleet-relay` 是可选组件：部署在一台有公网 IP 的 VPS 上，agent 和客户端都只发起**出站**连接。

```
公司主机 (NAT)  fleetd ──TLS──▶ fleet-relay (公网 VPS) ◀──TLS── fleet 客户端 (家)
                                  │
                                  └─ 按 host name 配对，转发到 agent 的 127.0.0.1:7443 / 22
```

- agent 启动时向 relay 建立 8 条空闲 TLS 连接（60 秒轮换），relay 按 agent 的 `name` 保存空闲连接
- 客户端探测/文件传输：客户端连接 relay，请求 `host + target=7443`，relay 取一条空闲 agent 连接配对；之后客户端在隧道里做**端到端 TLS** 到 agent（token + 证书指纹不变）
- 客户端 SSH：生成的 ssh 配置使用 `ProxyCommand fleet relay-dial --host <name> --target 22`，隧道打通后由客户端与 agent 的 `sshd` 端到端握手，不需要本地端口转发
- relay 只转发 TCP 字节：看不到 agent TLS 内容、token、SSH 密钥；relay 自身有 TLS + 独立 relay token + 证书指纹
- agent 只允许 relay 转发到自己的 agent 端口和 `ssh_port`，不能访问其他端口

### 部署

**1. 公网 VPS 上安装 relay**

```bash
sudo ./scripts/install-relay.sh --bin ./bin/fleet-relay-linux-amd64 --listen 0.0.0.0:7443
```

记下输出的 **relay 令牌** 和 **证书指纹**，并在云安全组/防火墙放行 TCP 7443。

**2. 公司/家里主机的 agent 指向 relay**

```bash
sudo ./scripts/install-agent.sh --bin ./bin/fleetd-linux-amd64 --user wk \
  --relay-addr <VPS公网IP>:7443 \
  --relay-token <relay-token> \
  --relay-fingerprint <relay-fingerprint>
```

Windows 管理员 PowerShell：

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\install-agent.ps1 `
  -Bin .\bin\fleetd-windows-amd64.exe -Root "C:\Users\me" -Name office-pc `
  -RelayAddr <VPS公网IP>:7443 -RelayToken <relay-token> -RelayFingerprint <relay-fingerprint>
```

> 只通过 relay 访问时，可把 agent 的 `listen` 改成 `127.0.0.1:7443`（不对外暴露 7443）；agent 仍然会主动连 relay。
> 也可以直接编辑 `fleetd.json` 的 `relay` 字段，然后重启服务。

**3. 客户端添加主机**

```bash
fleet add --name office-pc \
  --addr 192.168.1.20:7443 \
  --token <agent-token> \
  --user wk \
  --relay-addr <VPS公网IP>:7443 \
  --relay-token <relay-token> \
  --relay-fingerprint <relay-fingerprint>
```

- **`--name` 必须等于 agent 配置里的 `name`**（relay 用这个名字路由；默认是主机名）
- `--addr` 仍然保留内网地址（用于确定 agent 端口）；relay 模式下实际拨号走 relay
- 之后 `fleet ls` / `fleet ssh <name>` / `fleet cp` 全部走 relay，无需额外配置
- TUI 里 `a`/`e` 表单最后三个字段可填 `Relay 地址`、`Relay Token`、`Relay 指纹`；`fleet hosts` 的 `RELAY` 列显示是否配置
- 已有主机加 relay：`fleet edit <name> --relay-addr ... --relay-token ... --relay-fingerprint ...`；取消 relay：`fleet edit <name> --relay-addr ""`

**4. 验证**

```bash
fleet ping office-pc
fleet ssh office-pc -- 'hostname'
```

如果报 `host is not connected to the relay`，依次检查：agent 是否运行、agent 的 relay 地址/令牌/指纹、客户端 `--name` 是否与 agent 的 `name` 一致、VPS 安全组是否放行 7443。

### 性能与安全

- 延迟 ≈ 客户端→VPS + VPS→agent（多一跳），探测/SSH 仍是 1–2 个 RTT；大文件吞吐受 VPS 带宽限制
- relay token 是共享密钥；泄露者能按 host 名建立隧道，但访问 agent API 仍需 agent token，SSH 仍需密钥/密码
- relay 证书、agent 证书、SSH host key 三层独立固定，relay 无法中间人解密
- relay 是单点：挂了则跨网络不可用；后续可扩展多 relay / P2P 打洞

## TUI

```
 fleet v0.3.0  │  4 台主机  ● 1 在线  ○ 3 离线  │  2026-12-26 11:45:33
  名称           地址                     延迟 系统               显卡                           负载    内存  运行
✖ badfp          127.0.0.1:17443             -
○ dead           127.0.0.1:1                 -
● local          127.0.0.1:17443         3.4ms Ubuntu 24.04.5     RTX 4060 Laptop GPU (8 GB)     1.54    44%   1h13m
● gpu-box        10.0.0.8:7443           1.1ms Ubuntu 22.04.4    8× A100-SXM4-80GB (80 GB)      0.42    12%   31d2h
 上次刷新 2s · 每 10s 自动刷新
↑↓ 选择 · Enter 登录 · i 详情 · u 上传 · d 下载 · a 添加 · e 编辑 · x 删除 · s 排序 · r 刷新 · / 过滤 · ? 帮助 · q 退出
```

详情页会显示完整版本（例如 `Windows Server 2022 Datacenter 21H2 (20348.3207)`）和多卡显存合计：

```
  系统        Windows 11 Pro 23H2 (22631.4890) (windows/amd64)
  内核        10.0.22631
  显卡        2× RTX 4090 (24 GB)
  显存合计    48 GB（2 张）
```

| 按键 | 功能 |
| --- | --- |
| `↑` `↓` / `j` `k` | 移动 |
| `PgUp` `PgDn` / `g` `G` | 翻页 / 首尾 |
| `Enter` | SSH 登录（退出后自动回到 TUI） |
| `←` `→` / `Home` `End` | 在输入框/表单中移动光标 |
| `Ctrl+V` | 从系统剪贴板粘贴（终端粘贴快捷键也可用） |
| `y` | 复制选中主机的 SSH 命令到剪贴板 |
| `i` | 详情（系统、负载、内存、磁盘、IP、指纹、SSH 命令） |
| `u` | 上传：`本地路径 [-> 远程路径]`，默认 `~/` |
| `d` | 下载：`远程路径 [-> 本地路径]`，默认 `~/Downloads` |
| `a` / `e` / `x` | 添加 / 编辑 / 删除主机 |
| `s` | 排序：名称 → 延迟 → 地址 |
| `r` | 立即刷新 |
| `/` | 过滤（名称/地址/标签/备注），`Esc` 清除 |
| `?` | 帮助 |
| `q` / `Ctrl+C` | 退出 |

上传/下载路径和添加主机表单都支持粘贴：终端的 `Ctrl+Shift+V` / `Cmd+V` 会以 bracketed paste 发送，也可以直接按 `Ctrl+V` 读取系统剪贴板。输入框显示真实终端光标，支持 `←/→`、`Home/End`、`Delete`、`Ctrl+U`、`Ctrl+W` 编辑；`Tab` / `Shift+Tab` 切换表单字段。

## CLI

```text
fleet ls [--json] [--offline]     探测并输出表格 / JSON（末尾 AGENT 列为 agent 版本）
fleet ping [name...]              在线状态与延迟（有离线主机时退出码 1）
fleet info <name>                 完整主机信息（JSON）
fleet ssh <name> [-- cmd...]      登录或执行远程命令
fleet cp <src> <dst>              local <-> name:path
fleet add / edit / rm / hosts     主机管理
```

`fleet ls --json` 适合接入监控/脚本；`fleet ping` 适合 cron 告警。

## 系统版本与 GPU 采集

| 平台 | 系统版本 | GPU |
| --- | --- | --- |
| Linux | `/etc/os-release` 的 `PRETTY_NAME`（如 `Ubuntu 24.04.5 LTS`）+ 内核版本 | `nvidia-smi` 查询型号和显存；AMD/Intel 读取 `/sys/class/drm/*/mem_info_vram_total`、`lmem_total_bytes`；型号经 `lspci` 解析 |
| Windows | 注册表 `CurrentVersion` 的 `ProductName`、`DisplayVersion`、`CurrentBuildNumber`、`UBR`（如 `Windows 11 Pro 23H2 (22631.4890)`） | 显示驱动注册表键 `DriverDesc` + `HardwareInformation.qwMemorySize`（WMI 的 `AdapterRAM` 超过 4 GB 会截断，不使用） |

- 相同型号、相同显存的卡自动聚合，显示为 `8× A100-SXM4-80GB (80 GB)`；详情页额外显示总显存。
- agent 启动时采集一次，之后每 60 秒刷新；`nvidia-smi` 不存在时回退到 `/proc/driver/nvidia`（只有型号，没有显存）。
- 表格列宽不足时优先保留显存括号，自动缩短型号：`RTX 4060 Laptop GPU (8 GB)` → `RTX 4060 (8 GB)`。
- 列表里 `无` 表示在线但未检测到 GPU；离线主机显示 `-`。

## 版本与兼容性

- 当前版本 **0.3.0**：新增 `fleet-relay` 跨网络 NAT 穿透；保留 0.2.0 的精确系统版本、GPU/显存与 `capabilities` 能力声明。
- 新版 agent 在 `/v1/info` 中返回 `"capabilities": ["os_detail", "gpu"]`；0.1.0 旧版 agent 没有该字段。
- 客户端按能力判断：
  - 旧版 agent 的“显卡”列显示 `旧版 agent`，详情页 `Agent` 一行提示“旧版，不支持系统版本/GPU 详情”；
  - `fleet ls` 末尾的 `AGENT` 列显示具体 agent 版本（如 `0.1.0` / `0.2.0`）；
  - 新版 agent 即使没有 GPU 也会显示 `无`，可与旧版区分。
- 升级其他主机只需替换 agent 二进制并重启服务，**不需要重新 `fleet add`**，token、证书、指纹都不变。
- 其他笔记本要显示 GPU/系统版本列，需要更新 `fleet` 客户端二进制（`hosts.json` 不用改）。
- 查看版本：`fleet --version`、`fleetd version`、`fleet info <host> | jq .agent_version`。

## 速度是怎么做到的

1. **系统 ssh + ControlMaster**：`ControlPath`/`ControlPersist 15m` 复用已建立的 TCP + SSH 会话，第二次登录只需一个 RTT（实测 11ms）。配置写在独立的 `~/.config/fleet/ssh_config`，不污染你的 `~/.ssh/config`。
2. **并发探测**：所有主机同时探测，单机超时默认 1.5s，互不阻塞。
3. **TLS 1.3 + 会话复用**：客户端为每个主机缓存 TLS session ticket 和 HTTP keep-alive，后续探测只发一个 GET。
4. **关闭不必要开销**：SSH 关闭 GSSAPI、压缩；HTTP 禁用压缩和 HTTP/2，避免大文件流控开销。
5. **agent 无状态**：信息读取 `/proc`（Linux）或 Win32 API（Windows），响应只有几百字节 JSON。

可选的 sshd 加速（服务端 `/etc/ssh/sshd_config`）：

```text
UseDNS no
GSSAPIAuthentication no
```

## 安全模型

- **传输**：TLS 1.3（仅 ECDSA P-256 / X25519），每个 agent 启动时自签 CA + 服务端证书。
- **身份**：客户端固定叶子证书 SHA-256 指纹（TOFU，可在 `fleet add --fingerprint` 时显式指定）；所有 API 需要 `Authorization: Bearer <token>`，token 32 字节随机。
- **文件沙箱**：agent 只允许访问 `root` 内的路径，拒绝 `..`、绝对路径逃逸和指向外部的符号链接。
- **最小权限**：Linux agent 以普通用户运行；systemd 开启 `NoNewPrivileges`、`PrivateTmp`。
- **SSH**：使用系统 ssh 的密钥/agent，host key 采用 `accept-new`（TOFU）并写入独立 `known_hosts`。

加固建议：
- 不要把 7443 直接暴露到公网；优先放在 WireGuard/Tailscale/内网，或配合 `allowed_ips`。
- 定期轮换 token：agent 上 `fleetd init -reset-token`，然后客户端 `fleet edit <name> --token <新token>`。
- Windows 安装脚本会把配置目录 ACL 限制为 SYSTEM/Administrators。

## 配置

**客户端** `~/.config/fleet/hosts.json`（Windows: `%APPDATA%\fleet\hosts.json`，权限 0600）：

```json
{
  "hosts": [
    {
      "name": "home",
      "addr": "192.168.1.10:7443",
      "token": "…",
      "fingerprint": "sha256:…",
      "ssh_user": "wk",
      "ssh_port": 22,
      "ssh_key": "~/.ssh/id_ed25519",
      "tags": ["home", "nas"],
      "note": "家里的 NAS",
      "timeout_ms": 1500
    }
  ],
  "refresh_sec": 10,
  "sort": "name"
}
```

**服务端** `~/.config/fleet/fleetd.json`（systemd 安装为 `/etc/fleet/fleetd.json`）：

```json
{
  "listen": "0.0.0.0:7443",
  "token": "…",
  "cert": "/etc/fleet/server.crt",
  "key": "/etc/fleet/server.key",
  "root": "/home/wk",
  "name": "home-nas",
  "tags": ["home"],
  "ssh_port": 22,
  "allowed_ips": ["192.168.1.0/24", "10.8.0.0/24"],
  "max_upload_bytes": 0
}
```

`allowed_ips` 留空表示不限制来源 IP；`max_upload_bytes` 为 0 表示不限制。

## 常用命令

```bash
fleetd init  -config /etc/fleet/fleetd.json -listen 0.0.0.0:7443 -root /home/wk -name home-nas
fleetd run   -config /etc/fleet/fleetd.json -verbose
fleetd show  -config /etc/fleet/fleetd.json     # 打印 token / 指纹 / 客户端命令
fleetd version
```

`fleetd init` 是幂等的：重复执行会保留已有 token 和证书；`-reset-token` 才会轮换 token。

## 目录结构

```
cmd/fleet/          客户端入口（TUI + CLI）
cmd/fleetd/         agent 入口
cmd/fleet-relay/    公网 relay 入口（NAT 穿透）
internal/agent/     TLS 服务、信息采集、文件沙箱、relay 连接池
internal/client/    配置、探测、传输、SSH、TUI、relay 拨号
internal/relay/     relay 服务端（配对、转发）
internal/proto/     协议类型、relay 控制帧
scripts/            安装脚本（Linux / Windows / relay）
```

## 卸载

```bash
# Linux 系统级
sudo systemctl disable --now fleet-agent
sudo rm /etc/systemd/system/fleet-agent.service /usr/local/bin/fleetd
sudo rm -rf /etc/fleet

# Linux 用户级
systemctl --user disable --now fleet-agent
rm ~/.local/bin/fleetd ~/.config/systemd/user/fleet-agent.service
rm -rf ~/.config/fleet

# 客户端
rm ~/.local/bin/fleet

# relay（VPS）
sudo systemctl disable --now fleet-relay
sudo rm /etc/systemd/system/fleet-relay.service /usr/local/bin/fleet-relay
sudo rm -rf /etc/fleet-relay
```

Windows：`Stop-Service FleetAgent; sc.exe delete FleetAgent`，删除 `C:\Program Files\Fleet` 和 `C:\ProgramData\fleet`。

## 已知限制 / 后续计划

- 文件传输暂不支持目录（先打包成 tar/zip）；下一步可加 tar 流式上传、断点续传。
- GPU 列表每 60 秒刷新，热插拔/换卡后最多延迟 1 分钟；NVIDIA 显存依赖 `nvidia-smi`。
- 直连模式没有中心协调器；跨网络可用 `fleet-relay`（需要一台公网 VPS，多一跳延迟）。
- relay 需要公网 VPS；relay 模式下客户端 `--name` 必须与 agent 的 `name` 一致；暂未做 P2P 打洞。
- 可扩展：P2P 打洞、多 relay 高可用、端口转发（`ssh -L` 快捷方式）、Wake-on-LAN、mDNS 自动发现、agent 自更新、Web 面板。
