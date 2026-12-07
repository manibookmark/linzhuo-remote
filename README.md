# 邻桌 Linzhuo

**邻桌 Linzhuo** 是一款采用 MIT 协议开源的 **Windows & macOS 纯局域网远控软件**。免注册账号、不经云端中转、无画质与时长限制——同一局域网下的两台或多台电脑打开邻桌，选中附近设备，对方同意后即可低延迟直连控制。

- **官网与最新下载**：[https://lz.zj-ai.cn/](https://lz.zj-ai.cn/)
- **高速镜像与校验**：[https://yl.zj-ai.cn/linzhuo/](https://yl.zj-ai.cn/linzhuo/)
- **GitHub Releases**：[https://github.com/manibookmark/linzhuo-remote/releases](https://github.com/manibookmark/linzhuo-remote/releases)

## 核心特性

- **纯局域网直连，免账号无中转**：通过同一网段 UDP `48732` 广播自动发现附近设备，信令采用校验证书指纹的 TLS，画面、音轨与键鼠全部走 WebRTC P2P 直连，数据不出局域网。跨网段或禁用广播的环境可通过 `lanremote://` 配对链接直连。
- **Windows / macOS 原生客户端完整互通**：同时支持作为主控端与被控端，提供 **Windows 10 / 11（64 位）** 安装版 / 绿色版，以及 **macOS 12.0+** Apple Silicon & Intel 通用 `.dmg` 安装包。
- **硬件零拷贝编码与超低延迟串流**：
  - Windows 优先采用 DXGI `ddagrab` + `NVENC` / `Quick Sync` / `AMF` 硬件零拷贝编码，必要时自动回退 `libx264`；
  - macOS 12.3+ 采用原生 `ScreenCaptureKit` + `VideoToolbox` 零拷贝直推 H.264 RTP（macOS 12.0–12.2 自动降级 `avfoundation`）；
  - 内置零缓冲 `playout-delay` RTP 扩展、Wi-Fi 突发流控、RTX 丢包重传与 2 秒短 GOP 快速恢复，支持会话内在线切换画质不断连。
- **多机无缝快切与后台自动省资源**：单窗口可同时连接多台局域网电脑，使用快捷键（默认 `Ctrl+Alt+←/→`，可在设置自定义）在窗口或全屏模式下瞬切；切入后台的被控端会自动暂停视频采集以释放 GPU/CPU 与局域网带宽；按 `F11` 进入原生极简全屏（`Esc` 留给远端使用）。
- **Win ↔ Mac 跨系统键鼠映射**：Windows 与 macOS 互控时默认启用「快捷键习惯映射」：`Ctrl ↔ Cmd ⌘`、`Win ↔ Control ⌃`、`Alt ↔ Option ⌥`，Windows 控 Mac 时 `Alt+Tab` 自动映射为 `Cmd+Tab` 切换应用，并保留 `Win+C` 发出真实 Mac `⌃C`（终端中断）。可在设置中一键切换为「物理键位原样透传」，并支持反转跨系统滚轮方向。
- **双向语音、智能音轨驻留与全局剪贴板**：
  - 被控端系统声音自动回传主控端；多机切换时，若上一台电脑正在发声，默认保留其声音输出并在右上角提供一键交接按钮；
  - 主控端麦克风可作为被控端语音输入（`Ctrl+Alt+M` 随时开关，自带防啸叫与本机静音保护；被控端在设置内支持一键安装 Windows VB-Cable 或 macOS BlackHole 2ch 虚拟声卡）；
  - 远程画面内直接 `Ctrl+C` / `Ctrl+V`（Mac 为 `Cmd+C/V`）双向复制粘贴文本与文件（单文件上限 `512 MiB`）。
- **无显示器主机与无人值守（Windows）**：支持一键开启 `LinzhuoService` 系统服务与微软 WHQL 签名的 Parsec 虚拟显示器（VDD，需 Windows 10 1903+ / Windows 11），覆盖拔掉显示器开机直连、锁屏界面（支持发送 `Ctrl+Alt+Del`）、UAC 管理员弹窗与退出 RDP 会话后自动夺回控制台；连接时自动按主控端最佳分辨率拉起虚拟屏，断开后自动卸载。离线设备自动记住网卡地址，支持 Wake-on-LAN 一键唤醒。
- **签名静默更新与局域网一键同步升级**：所有官方更新均经 Ed25519 签名与 SHA-256 双重校验，支持从主控端一键同步升级局域网内全部受控电脑并自动重连；内建「全网诊断日志」聚合查看与导出。

## 快速上手

### 1. Windows 桌面版（Windows 10 / 11，64 位）

> 系统要求：64 位 Windows 10 / Windows 11（不支持 Windows 7 / 8 / 8.1 及 32 位系统）；依赖 Microsoft Edge WebView2 Runtime（Windows 11 及已更新的 Windows 10 默认内置）。可选的「无显示器虚拟屏（Parsec VDD）」需 Windows 10 1903 及以上或 Windows 11。

1. 从 [邻桌官网](https://lz.zj-ai.cn/) 或 [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases) 下载 `Linzhuo-*-windows-x64-setup.exe`（或免安装绿色单文件 `Linzhuo-*-windows-x64.exe`）。
2. 两台电脑接入同一局域网并打开「邻桌」；首次运行如系统尚无 FFmpeg，应用会自动联网下载并校验轻量版视频组件（约 39 MB），就绪后即可纯离线局域网远控。
3. 在「附近设备」点选目标电脑发起连接，对方点击「允许」后即可操作。

### 2. macOS 通用版（macOS 12.0+，Apple Silicon & Intel）

1. 下载 `Linzhuo-*-macos-universal.dmg`，将 `Linzhuo.app` 拖入「应用程序」。
2. 首次打开若遇到 macOS 未公证拦截提示，可在「系统设置 → 隐私与安全性」点击「仍要打开」，或在终端执行一次：
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. 仅作为主控端控制其他电脑时**无需额外权限**；作为被控端时，按首页引导条依次授权「屏幕录制」与「辅助功能」并点击「立即重启邻桌生效」即可（系统声音共享需 macOS 13.0+）。

### 常用快捷键

| 快捷键 | 作用 |
| --- | --- |
| `F11` | 切换原生极简全屏（`Esc` 保留在远端会话内使用） |
| `F8` | 释放当前远控键鼠焦点 |
| `Ctrl+C` / `Ctrl+V`（Mac 为 `Cmd+C/V`） | 跨设备双向复制粘贴文本与文件（最高 512 MiB） |
| `Ctrl+Alt+M` | 开关主控端到被控端的远程麦克风语音输入 |
| `Ctrl+Alt+←` / `Ctrl+Alt+→` | 多台远控设备间无缝切换（可在设置中自定义） |
| `Ctrl+Alt+End` | 向 Windows 无人值守被控端发送 `Ctrl+Alt+Del` |

## 画质档位

| 预设 | 说明 | 分辨率上限 | 帧率上限 | 码率上限 |
| --- | --- | ---: | ---: | ---: |
| 自动（推荐） | 综合屏幕、GPU 与有线/Wi-Fi 网络动态适配 | 自适应 | 60 fps | 动态自适应 |
| 原画优先 | 高清大屏与细节优先 | 3840 × 2160 | 60 fps | 14 Mbps |
| 高清流畅 | 日常办公与多机切换均衡 | 1920 × 1080 | 60 fps | 10 Mbps |
| 均衡 | 兼顾清晰度与低带宽占用 | 1920 × 1080 | 30 fps | 5 Mbps |
| 流畅省资源 | 弱 Wi-Fi 或老旧设备省资源模式 | 1280 × 720 | 30 fps | 2.5 Mbps |

> 远控过程中可随时在顶部悬浮栏在线切换画质，无需断开重连。

## 命令行模式

除桌面版外，也支持无界面命令行运行（监听默认 TCP/UDP `48731`，可用 `--listen` 指定网卡与端口）：

```bash
# 被控端（终端会输出一次性配对链接）
lanremote host

# 主控端（在本机浏览器打开终端提示的 127.0.0.1 地址并粘贴配对链接）
lanremote view
```

## 从源码构建

需要 Go 1.25 或更高版本。

```bash
go test ./...
go build ./cmd/lanremote
```

- **构建 Windows 桌面版与安装包**（需 PowerShell 与 [Inno Setup](https://jrsoftware.org/inno-setup/downloads)）：
  ```powershell
  .\scripts\build-windows.ps1 -Version 0.8.7 -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version 0.8.7 -PackageDir dist -OutputDirectory dist
  ```
- **构建 macOS 通用版（`.app` / `.dmg`）**：
  ```bash
  ./scripts/build-macos.sh --version 0.8.7
  ```
- **构建官网静态站点**（位于 `website/`，需 Python `fonttools`、`brotli`、`Pillow`）：
  ```powershell
  .\website\build.ps1
  ```
- **自建签名更新源**：项目内置 `cmd/linzhuo-release`，支持生成 Ed25519 密钥对并对安装包与更新清单签名。

## 许可证与第三方致谢

- 项目源码采用 **[MIT License](LICENSE)** 开源。
- 应用界面与官网品牌字标内嵌开源中文字体 **[永乐简体常用版](https://yl.zj-ai.cn/)**，按 **[SIL OFL 1.1](assets/brand/OFL-Yongle.txt)** 协议分发。
- 第三方组件与依赖说明见 [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt)。
