# 邻桌 Linzhuo

**邻桌 Linzhuo** 是一款采用 MIT 协议开源的局域网远控软件。Windows 和 macOS 提供原生桌面客户端，Linux 版提供浏览器主控界面和本机桌面共享。设备通过局域网直连，免注册账号，无时长限制。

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
- **Windows、macOS 与 Ubuntu 的快捷键**默认按物理键位传送。Windows 的 `Ctrl / Alt / Win` 对应 Ubuntu 的 `Ctrl / Alt / Super` 和 Mac 的 `Control / Option / Command`。在「跨系统键鼠映射」中选择「快捷键习惯映射」后，Mac 的 Command 对应 Windows 或 Ubuntu 的 Ctrl，Control 对应 Win 或 Super。已保存的模式会在升级后保留。
- **双向语音、智能音轨驻留与全局剪贴板**：
  - 被控端系统声音自动回传主控端；多机切换时，若上一台电脑正在发声，默认保留其声音输出并在右上角提供一键交接按钮；
  - 主控端麦克风可作为被控端语音输入（`Ctrl+Alt+M` 随时开关，自带防啸叫与本机静音保护；被控端在设置内支持一键安装 Windows VB-Cable 或 macOS BlackHole 2ch 虚拟声卡）；
  - 远程画面顶部会显示当前会话复制、粘贴文本与文件的组合键（单文件上限 `512 MiB`）。
- **Windows 锁屏与无人值守**可在被控电脑的邻桌设置中开启 `LinzhuoService`。普通锁屏可点击远程画面进入 Windows 登录。若系统要求 `Ctrl+Alt+Del`，可点击远控顶部的同名按钮，随后按 Windows 提示验证身份。服务发送该组合键需要 Windows 策略允许。[微软策略说明](https://learn.microsoft.com/zh-cn/windows/client-management/mdm/policy-csp-admx-winlogon#softwaresasgeneration)
- 无显示输出的 Windows 主机可另装微软 WHQL 签名的 Parsec 虚拟显示器（VDD，需 Windows 10 1903+ / Windows 11）。连接时按主控端分辨率创建虚拟屏，断开后卸载。无人值守服务也支持 UAC 管理员窗口及退出 RDP 后连接控制台。离线设备可通过 Wake-on-LAN 唤醒。
- **Windows 与 macOS 全网同步升级及诊断**。主控端可在同一物理局域网内一键为本机及附近设备同步分发经 Ed25519 签名和 SHA-256 校验的官方更新（私有组网/跨网段支持已「允许并记住」或已配对的受控电脑，配对记录持久化保存）；通过机主配对链接还可汇总「全网诊断日志」。

## 快速上手

### 1. Windows 桌面版与 Windows 7 SP1 兼容预览版

Windows 10 / 11 x64 使用正式版，桌面界面依赖 Microsoft Edge WebView2。可选的 Parsec 虚拟显示器需 Windows 10 1903 及以上或 Windows 11。Windows 7 SP1 使用独立的 32 位或 64 位兼容预览版，自带桌面界面和视频组件，支持在已登录的桌面上远控。Windows 8 / 8.1 暂无对应版本。

1. 在目标电脑上运行 [Windows 联网安装器](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.1-windows-online-setup.exe)，由安装器识别系统版本和位数。也可选 [Windows 10 / 11 x64 绿色单文件版](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.1-windows-x64.exe)或[各系统离线完整安装包](https://lz.zj-ai.cn/offline/)。
2. 两台电脑接入同一局域网并打开「邻桌」。Windows 10 / 11 正式版首次运行若缺少 FFmpeg，会联网下载并校验约 39 MB 视频组件。组件就绪后即可断网在局域网内使用。
3. 在被控机上点击「开启被控」，然后在主控机的「附近设备」点选目标电脑。两端均升级到 v0.9.4 后，Ubuntu 机主第一次可点「允许并记住」，以后同一台电脑从「附近设备」点选即可直接连接。Windows 无人值守服务使用机主分享的配对链接。

Windows 无人值守服务在局域网地址不变时，原配对链接可在电脑重启后继续使用。地址变更或服务证书到期时，从被控机复制新链接。要撤销已分享的服务链接，请在设置中卸载并重新安装无人值守服务。

Windows 7 SP1 兼容预览版从 2026.12.10 版起会自动检查同位数的更新。默认发现新版后询问是否「下载并重启」。在「帮助」中勾选「空闲时自动安装更新」后，邻桌会记住选择，在远控结束且本机共享已暂停时自动下载、校验、安装并重新打开。可在同一菜单关闭自动安装或手动检查。

### 2. macOS 通用版（macOS 12.0+，Apple Silicon & Intel）

1. 下载 `Linzhuo-*-macos-universal.dmg`，将 `Linzhuo.app` 拖入「应用程序」。
2. 首次打开若遇到 macOS 未公证拦截提示，可在「系统设置 → 隐私与安全性」点击「仍要打开」，或在终端执行一次：
   ```bash
   xattr -cr /Applications/Linzhuo.app
   ```
3. 如系统询问是否允许邻桌访问本地网络，请点「允许」，以便发现和连接其他电脑。仅作为主控端时可跳过屏幕录制和辅助功能授权。作为被控端时，按首页引导条依次授权「屏幕录制」与「辅助功能」并点击「立即重启邻桌生效」（系统声音共享需 macOS 13.0+）。

macOS v0.9.3 使用邻桌项目固定的自签证书。从旧的临时签名版第一次升级时，系统可能要求重新授予屏幕录制和辅助功能权限。v0.9.3 的更新器已移除升级时清除这两项授权的操作。后续版本沿用同一张证书和应用标识，权限能否沿用以本机 macOS 的实际提示为准。

### 3. Linux 桌面版

在 Linux 上控制其他电脑，只需邻桌和支持 WebRTC、H.264 的桌面浏览器。要让别人控制本机，还需要已登录的图形桌面及对应的采集组件。主控与被控都在普通用户会话中运行。

Ubuntu 主控可以在首页右上角「键鼠设置」切换映射。默认情况下，Ubuntu 控制 Mac 时按 Super+C 对应 Mac 的 ⌘C。Mac 控制 Ubuntu 时，在远程文本编辑器中用 Ctrl+C 把所选文本复制回 Mac，用 Ctrl+V 粘贴刚在 Mac 复制的文本；选择「快捷键习惯映射」后，对应按键是 ⌘C 和 ⌘V。双向剪贴板支持中文和多行纯文本，每次最多 60 KiB。Wayland 需要系统门户授权剪贴板，X11 需要 xclip 和 XFIXES。GNOME 终端的 Ctrl+Shift+C/V 使用 Ubuntu 本机剪贴板。[GNOME 终端快捷键](https://help.gnome.org/gnome-terminal/txt-copy-paste.html)

| 桌面会话 | 本机作为被控端的条件 |
| --- | --- |
| X11 / Xorg | 本地 `DISPLAY`、XTEST 扩展，以及带 `x11grab` 和 `libx264` 的 FFmpeg。共享当前 X 屏幕，多显示器拼接时会包含整个桌面。 |
| Wayland（Ubuntu 26.04 GNOME 已验证，其他桌面实验性） | 桌面门户同时提供 RemoteDesktop 和 ScreenCast、PipeWire，以及带 `pipewiresrc`、`x264enc` 和 RTP 插件的 GStreamer。开启时在系统授权窗口确认所选显示器与键鼠权限。系统撤销授权即停止共享。 |
| 纯终端 / 无图形会话 | 可运行命令行工具。本机被控需要图形会话；Linux 版暂不提供登录屏幕或无人值守服务。 |

可用 `echo "$XDG_SESSION_TYPE"` 查看当前会话。Wayland 桌面即使设置了 `DISPLAY`，邻桌仍通过系统门户申请授权。仅提供录屏的门户无法接收远程键鼠。系统声音回传另需 `pactl`、PulseAudio 或 PipeWire 的 PulseAudio 服务，以及带 `pulse` 输入和 `libopus` 的 FFmpeg。

**选择安装包**

Ubuntu 24.04 / 26.04 和 Debian 13 的 amd64、arm64 电脑可使用同一个 [Linux 联网安装脚本](https://yl.zj-ai.cn/linzhuo/downloads/linzhuo-linux-install.sh)。下载后，在该目录运行以下命令。

```bash
sudo bash ./linzhuo-linux-install.sh
```

脚本识别系统版本和架构，添加邻桌签名 APT 软件源，并按系统的无人值守更新策略配置后续升级。已安装官方 DEB 或 v0.9.5 完整离线包的用户无需卸载，运行一次脚本即可为现有的 `linzhuo` 主程序接入 APT。离线包随附的「检查邻桌更新」菜单仍可手动使用。

从 `.tar.gz` 解压后直接运行的便携副本需要手动更新。要改用 APT 管理的版本，请运行联网安装脚本，以后从系统应用菜单启动「邻桌」。

Ubuntu 用户可以直接下载 [x86-64 DEB](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.1-linux-amd64.deb) 或 [ARM64 DEB](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.1-linux-arm64.deb)。也可在[完整下载列表](https://yl.zj-ai.cn/linzhuo/)中选择对应架构和格式。

**Ubuntu 26.04 LTS 桌面版**默认使用 GNOME 50 与 Wayland。在下载目录运行下面的命令即可安装邻桌。APT 默认会一并安装屏幕共享所需的 GStreamer、PipeWire 插件和 H.264 编码器。部分组件来自 Ubuntu 的 `universe` 软件源。只用主控功能时，可在安装命令中加入 `--no-install-recommends`。[Ubuntu 26.04 LTS 发行说明](https://documentation.ubuntu.com/release-notes/26.04/summary-for-lts-users/)

```bash
sudo apt install ./Linzhuo-*-linux-$(dpkg --print-architecture).deb
```

首次共享 Ubuntu 时，点击「开启被控」，在 GNOME 系统弹窗里选择屏幕并允许远程交互。若系统提供记忆选项，可让它记住本次选择。要在以后打开邻桌时自动共享，可勾选「启动邻桌时开启被控」。系统权限被撤销或桌面门户要求重新授权时，需在 Ubuntu 本机确认。需要回传系统声音时，可安装 ffmpeg 和 pulseaudio-utils。

如果 Firefox 提示缺少 WebRTC H.264 解码能力，请联网让 Firefox 完成 OpenH264 组件下载，在「附加组件和主题 → 插件」中确认组件已启用，再重新连接。纯内网部署可提前完成这一步。[Mozilla OpenH264 说明](https://support.mozilla.org/en-US/kb/open-h264-plugin-firefox)

GNOME 高分屏可保留原有缩放。邻桌通过系统桌面门户将键鼠映射到所选显示器，Ubuntu 26.04 的 100%、150% 和 200% 缩放均已实测。此功能使用 `python3` 和 `libei1`，均在 DEB 推荐依赖中。若手动省略这些组件，邻桌会使用旧版输入接口，此时如有指针偏移，可补装两项依赖，或将被控显示器暂设为 100%。共享中调整显示布局导致会话结束时，重新点击「开启被控」并选择显示器即可。[XDG 屏幕与输入区域映射](https://flatpak.github.io/xdg-desktop-portal/docs/doc-org.freedesktop.portal.ScreenCast.html)

| 系统或硬件 | 选包与安装方式 |
| --- | --- |
| Ubuntu、Debian、Linux Mint、deepin、使用 APT 的银河麒麟版本、openKylin | 使用与系统架构一致的 `.deb`。例如在下载目录运行 `sudo apt install ./Linzhuo-*-linux-amd64.deb`。 |
| 统信 UOS V20 专业版 1070（x86-64） | 推荐下载 [amd64 便携包](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-1.0.1-linux-amd64.tar.gz)，解压后进入目录，以普通用户运行 `./linzhuo`。该系统的默认签名验证会拒绝安装邻桌 0.9.0 的 DEB。 |
| Fedora、RHEL、Rocky Linux、AlmaLinux、openEuler、使用 RPM 的麒麟版本 | 使用对应架构的 `.rpm`。例如 `sudo dnf install ./Linzhuo-*-linux-amd64.rpm`；openSUSE 可用 `zypper install`。 |
| Arch、Manjaro、Alpine 及其他发行版；希望免安装的用户 | 解压对应架构的 `.tar.gz`，在解压目录运行 `./linzhuo`。 |

安装包名中的 `amd64` 适用于 x86-64 的 Intel、AMD、海光和兆芯；`arm64` 适用于 AArch64 的飞腾和鲲鹏。龙芯 3A3000/4000 等小端 MIPS64 系统使用 `mips64le`（Debian 架构名 `mips64el`）。龙芯 3A5000/6000 的上游 LoongArch Linux ABI 使用 `loong64`。另提供 `riscv64` 包。可用 `uname -m` 和 `dpkg --print-architecture` 或 `rpm --eval '%{_arch}'` 核对。龙芯旧世界 ABI、申威 SW64 和 32 位系统目前没有对应包。发行版、系统 ABI、桌面组件均需匹配，具体机型仍需实测。[统信架构说明](https://faq.uniontech.com/desktopv25/e27f/1261) · [Go Linux 内核要求](https://go.dev/wiki/MinimumRequirements)

例如在 Debian / Ubuntu 上，X11 被控端可安装 `ffmpeg`。Wayland 被控端可安装下列媒体组件，并使用桌面自带的 GNOME 或 KDE 门户后端。其他发行版请通过其软件源安装相应组件；企业或精简版软件源提供的 H.264 编码器可能不同。

```bash
sudo apt install gstreamer1.0-tools gstreamer1.0-pipewire gstreamer1.0-plugins-base \
                 gstreamer1.0-plugins-good gstreamer1.0-plugins-ugly
```

**首次连接**

1. 从应用菜单启动「邻桌」，或在终端运行 `linzhuo`。启动器打开本机浏览器；也可以复制终端显示的完整本机地址。
2. 在同一局域网的 Mac 上打开「附近设备」，点击已开启被控的 Ubuntu。两端使用 v0.9.4 或更新版本时，第一次在 Ubuntu 页面点击「允许并记住」。下次再点设备名就能连，重启后也一样。若只想开放这一次，可选择仅允许本次。旧版主控仍可逐次确认。
3. 要撤销记住的授权，在 Ubuntu 的共享设置中点击「清除已记住的设备」。要停止当前共享，点击「暂停被控」。如果网络阻止局域网广播，仍可使用本次共享的配对链接。Linux 被控端支持双向纯文本剪贴板，文件传输和远程麦克风暂未集成。

Linux v0.9.2 可在页面顶部打开「本机日志」，查看摘要或原始日志，并导出为文本文件。

银河麒麟的公共网络防火墙可能拦截入站连接。开启被控后，从本次配对链接的 `IP:端口` 读取实际端口，请管理员仅允许可信主控 IP 访问被控机该端口的 TCP 和 UDP。Linux 图形界面 0.9.0 可能在重新开启被控后分配新端口，此时需核对防火墙规则并使用新配对链接。v0.9.1 可在开启被控前设定端口，默认使用 `48731`。如果链接可用但列表为空，请检查两台电脑是否在同一广播网段，以及接收设备是否允许可信局域网的 UDP `48732` 广播。

**v0.9.0 验证范围**

Ubuntu 26.04.1 LTS x86-64 虚拟机已验证 DEB 安装和双向使用。作为主控端，Firefox 161.0.1（Ubuntu 默认的 Snap 渠道）和 Firefox 160（Mozilla DEB）均在启用 OpenH264 后通过 WebRTC 解码了 H.264 画面，远端窗口收到鼠标点击和按键后，变化的画面传回浏览器。作为被控端，GNOME 50 在本机弹窗授权后共享了真实 Wayland 桌面。1920×1080 显示器设为 200% 缩放时，接收端正确解码 1280×720 画面，鼠标在屏幕不同位置命中目标。

其他环境中，x86-64 版已在 Ubuntu 24.04.5 用户空间验证 DEB 安装及启动，在 Alpine 3.22 虚拟桌面验证 X11 键鼠、WebRTC 画面传输和系统音频回传。KDE Plasma 6.3 已验证系统授权框，完整画面传输仍待验证。其他四种 CPU 架构已完成交叉编译与包内容校验。

### 信创桌面兼容性

两个环境均使用正式版 v0.9.0，在官方 amd64 Live 镜像的 X11 会话中开启被控。Windows 11 通过 Edge 打开邻桌主控页，验证了 H.264 画面、点击、拖动、滚轮、按键和断线后重连。

| 测试系统 | 安装方式 |
| --- | --- |
| 银河麒麟桌面 V10 SP1 2503 | 用 APT 安装 [amd64 DEB](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-0.9.0-linux-amd64.deb)。公共网络防火墙默认拦截了测试连接，按上文放行测试主控到被控机实际端口的 TCP 和 UDP 后连通。 |
| 统信 UOS V20 专业版 1070 | 解压 [amd64 便携包](https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-0.9.0-linux-amd64.tar.gz)，以普通用户运行 `./linzhuo`。 |

两套环境首次发送按键时均出现过重复输入，后续复测未再出现。物理机局域网直连及其他 CPU 架构仍待实机验证。

### Android 手机

在 Android 10 及以上手机上，从[邻桌官网](https://lz.zj-ai.cn/)下载并安装 APK，即可在「附近设备」中连接局域网电脑。连接意外中断后，手机会尝试连回同一台电脑。手机开启屏幕共享后，电脑也能从附近设备选择手机，由机主确认观看或操作。详见 [Android 使用说明](android/README.md)。

### 鸿蒙兼容性

HarmonyOS 原生应用需要单独适配。主控端可以复用邻桌的 WebRTC 会话界面，另需在鸿蒙端实现本地配对信令、证书指纹校验，并验证 ArkWeb 对 H.264 与数据通道的支持。当前页面依赖本机服务，直接在鸿蒙浏览器中打开另一台电脑的本机地址无法使用。[华为 ArkWeb 文档](https://developer.huawei.com/consumer/cn/doc/harmonyOS-guides/web-component-overview/)

鸿蒙电脑被控端可以用 AVScreenCapture 获取授权后的屏幕码流。华为从 API 26.0.0 起为 PC / 二合一设备提供键鼠模拟接口，需要申请 `ohos.permission.CONTROL_DEVICE` 并由用户手动授权。手机和平板的整机键鼠控制不能沿用此接口。目前没有邻桌鸿蒙安装包或真机验证结果。[华为屏幕捕获接口](https://developer.huawei.com/consumer/cn/doc/harmonyOS-references/capi-avscreencapture/) · [输入事件注入](https://developer.huawei.com/consumer/cn/doc/HarmonyOS-references/js-apis-inputeventclient/) · [受限权限](https://developer.huawei.com/consumer/cn/doc/harmonyOS-guides/restricted-permissions/)

### 常用快捷键

| 快捷键 | 作用 |
| --- | --- |
| `F11` | 切换原生极简全屏（`Esc` 保留在远端会话内使用） |
| `F8` | 释放当前远控键鼠焦点 |
| 默认键位下，Mac 控 Win 用 `Ctrl+C/V`，Win 控 Mac 用 `Win+C/V` | 跨设备双向复制粘贴文本与文件（最高 512 MiB） |
| `Ctrl+Alt+M` | 开关主控端到被控端的远程麦克风语音输入 |
| `Ctrl+Alt+←` / `Ctrl+Alt+→` | 多台远控设备间无缝切换（可在设置中自定义） |
| `Ctrl+Alt+End` | 向 Windows 无人值守被控端发送 `Ctrl+Alt+Del` |

## 画质档位

| 预设 | 说明 | 分辨率上限 | 帧率上限 | 码率上限 |
| --- | --- | ---: | ---: | ---: |
| 自动（推荐） | 综合屏幕、GPU 与有线/Wi-Fi 网络动态适配 | 自适应 | 60 fps | 动态自适应 |
| 原画优先 | 高清大屏与细节优先 | 3840 × 2160 | 60 fps | 14 Mbps |
| 超清 2.5K | Retina / 2K 屏清晰度与 60fps 流畅兼得 | 2560 × 1600 | 60 fps | 12 Mbps |
| 高清流畅 | 日常办公与多机切换均衡 | 1920 × 1080 | 60 fps | 10 Mbps |
| 均衡 | 兼顾清晰度与低带宽占用 | 1920 × 1080 | 30 fps | 5 Mbps |
| 流畅省资源 | 弱 Wi-Fi 或老旧设备省资源模式 | 1280 × 720 | 30 fps | 2.5 Mbps |

> 远控过程中可随时在顶部悬浮栏在线切换画质，无需断开重连。

## 命令行模式

除桌面版外，也支持无界面命令行运行（监听默认 TCP/UDP `48731`，可用 `--listen` 指定网卡与端口）：

```bash
# 被控端（终端会输出配对链接，停止本次共享后失效）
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
  .\scripts\build-windows.ps1 -Version 0.9.1 -Output dist/Linzhuo.exe
  .\scripts\build-installer.ps1 -Version 0.9.1 -PackageDir dist -OutputDirectory dist
  ```
- **构建 macOS 通用版**。默认使用钥匙串中的 Developer ID Application 证书。将下面的团队 ID 替换为发布团队的实际值，后续版本沿用同一团队。
  ```bash
  MACOS_TEAM_ID=YOURTEAMID VERSION=1.0.1 bash scripts/build-macos.sh
  ```
  GitHub Actions 读取仓库变量 `MACOS_TEAM_ID`。将含证书与私钥的加密 P12 文件编码为 Base64，存为仓库密钥 `MACOS_CERTIFICATE_P12_BASE64`，将 P12 密码存为 `MACOS_CERTIFICATE_PASSWORD`。

  本机开发可运行 `MACOS_ADHOC_BUILD=1 bash scripts/build-macos.sh`。临时签名包默认输出到 `dist/local-macos/`，重新构建后可能需要再次授权。

  官网从 v0.9.3 起沿用同一张项目代码签名证书和私钥。GitHub Actions 默认使用 `signing_mode=project`。将证书的 40 位 SHA-1 指纹设为仓库变量 `MACOS_PROJECT_CERT_SHA1`，将加密 P12 的 Base64 和密码分别存为仓库密钥 `MACOS_PROJECT_P12_BASE64`、`MACOS_PROJECT_P12_PASSWORD`。发布时传入现有 Ed25519 更新公钥 `public_key`，客户端会从官网获取签名更新。

  本机可用同一张证书测试两个版本。先将证书和私钥导入构建钥匙串，再运行
  ```bash
  export MACOS_SIGNING_MODE=project MACOS_PROJECT_CERT_SHA1=你的证书指纹
  VERSION=1.0.1 bash scripts/build-macos.sh
  VERSION=1.0.1 bash scripts/build-macos.sh
  ```
  未设置 `PUBLIC_KEY` 的本机试验包写入 `dist/trial-macos/`。把第一版安装到「应用程序」，授予屏幕录制和辅助功能权限，再用第二版覆盖同一路径。重新连接后分别检查能否看到画面和控制键鼠。构建时提供 `PUBLIC_KEY` 即可启用官网在线升级并输出到 `dist/`。独立试验更新源可通过 `MANIFEST_URL` 和对应的 `PUBLIC_KEY` 指定。
- **构建 Linux 开发包**（Bash、Go、GNU tar 与 gzip）。在仓库根目录运行；默认构建宿主机架构的便携包。安装 nFPM 后加 `--native` 可同时生成带应用菜单入口的 DEB 和 RPM。产物写入 `dist/`，可用 `OUT_DIR` 指定目录。
  ```bash
  bash scripts/build-linux.sh
  GOARCH=arm64 VERSION=0.0.0-dev bash scripts/build-linux.sh --native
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
