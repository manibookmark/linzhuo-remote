# 邻桌 Linzhuo

邻桌是开源局域网远控软件。两台电脑打开同一个程序，选择附近设备，对方同意后即可操作远程桌面。会话通过局域网直连。

[邻桌官网](https://lz.zj-ai.cn/)

## Windows 桌面版

1. 从 [邻桌下载页](https://yl.zj-ai.cn/linzhuo/) 或 [GitHub Releases](https://github.com/manibookmark/linzhuo-remote/releases) 下载 Windows x64 的 `.exe` 安装包，在两台电脑上安装并打开「邻桌」。安装版可以从 Windows 开始菜单打开。
2. 在操作端的「附近设备」里点另一台电脑的名字，在被控电脑上点击「允许」。
3. 点击远程画面即可操作，`F8` 释放键鼠焦点，`F11` 切换全屏。默认使用原画优先，Wi‑Fi 抖动时可选 Wi‑Fi 档重新连接。

拖动窗口顶部可移动窗口，右上角可最小化、最大化或最小化到系统托盘（右键托盘图标或在「设置与更新」中可完全退出）。首次开启时，若 Windows 防火墙询问网络访问，请允许可信的专用网络。Windows 桌面界面使用 Microsoft Edge WebView2。首次运行时，如本机尚无 FFmpeg，邻桌会联网从上游下载并校验视频组件，随后可离线远控。 [FFmpeg 下载与 Windows 构建来源](https://ffmpeg.org/download.html)

官方 Windows 版打开后会自动检查更新。发现新版本时，顶栏会显示轻提示，可在「设置与更新」查看更新说明并下载。更新会核对 Ed25519 签名与 SHA-256 哈希，随后调用新版 Inno Setup 安装包静默覆盖安装并自动重启；若遇安全软件拦截，也可直接打开已下载的安装包目录手动双击升级。

自动发现使用同一局域网网段的 IPv4 广播，端口为 UDP `48732`。交换机连线和 Wi‑Fi 可以混用。发现列表一直为空时，可以打开首页的手动连接区，用另一台电脑的配对链接连接。访客网络的设备隔离会阻止直连。

## 会话工具

- **键鼠和全屏**。鼠标跟随远程画面的实际显示区域，拖动保持按下和松开顺序。`F11` 在当前显示器进入全屏，按 `Esc` 或点全屏工具栏可退出。
- **文字剪贴板**。两端使用新版 Windows 桌面版时，点击画面后可以用 `Ctrl+C` 和 `Ctrl+V` 双向复制粘贴纯文本。工具栏也提供剪贴板操作。
- **文件互传**。主控端可把文件发送到被控电脑的 `下载/Linzhuo`。被控电脑也可以选文件给主控端下载。发送到被控电脑时同名文件会另起名称，单文件上限为 512 MiB。
- **远端声音**。在工具栏打开声音后，主控端可听到 Windows 被控端默认播放设备的系统声音。
- **局域网唤醒**。在手动连接区打开「网络唤醒」，选用发现记录中的网卡地址，或填写目标网卡的 MAC 地址。被控电脑需要预先支持并启用 Wake-on-LAN。

## 命令行模式和 macOS

1. 在**被控电脑**安装带 H.264 编码器的 FFmpeg。Windows 需要包含 `ddagrab` 的较新版本，运行 `ffmpeg -filters` 可以查看。macOS 需要 `avfoundation` 输入设备，并允许被控端使用辅助功能和屏幕录制。
2. 在被控电脑运行 `lanremote host`。终端会显示配对链接，复制到自己的主控设备。
3. 在**主控电脑**运行 `lanremote view`。在本机 Chrome 或 Edge 中打开终端里的 `http://127.0.0.1:…`，粘贴配对链接并连接。看到桌面后点击画面即可操作。`F8` 释放键鼠焦点，全屏时可用 `Esc` 退出全屏。

macOS 可用 `go build -o lanremote ./cmd/lanremote` 从源码构建命令行版，再运行 `./lanremote host` 或 `./lanremote view`。也可以用 `go run ./cmd/lanremote` 直接运行。构建使用 Go 1.25 或更新版本。

命令行模式默认使用一个有效的局域网地址，并在该地址上监听 TCP 和 UDP `48731`。如果有多个网络接口，可运行 `lanremote host --listen 192.168.1.20:48731`，将地址换成另一台电脑能够访问的地址。防火墙需要允许被控端在可信局域网接收配对链接中的 TCP 和 UDP 端口。交换机连线和 Wi‑Fi 可以混用，只要路由允许设备互相访问。访客网络的设备隔离会阻止直连。

附近设备每次发起远控时都需要对方同意。手动配对链接含有读取和控制权限，当前进程运行期间可以用同一链接重新连接。关闭被控端或重启后，旧链接失效。被控端同一时间接受一个会话。

## 画质与性能

| 预设 | 分辨率上限 | 帧率上限 | 目标码率 |
| --- | ---: | ---: | ---: |
| 原画优先（默认） | 3840 × 2160 | 60 fps | 32 Mbps |
| Wi‑Fi | 1280 × 720 | 30 fps | 3 Mbps |
| 均衡 | 1920 × 1080 | 30 fps | 6 Mbps |
| 有线 | 1920 × 1080 | 60 fps | 10 Mbps |

视频保留屏幕比例，原画优先尽量保留被控屏的实际分辨率，编码上限为 4K。连接时选择预设，切换预设需要重新连接。浏览器显示收到的分辨率、帧率和网络往返时间。测量点击到画面变化的完整延迟时，可以用高速相机同时拍到输入和屏幕响应。

会话协商走校验证书指纹的 TLS，画面和键鼠用直连 WebRTC，按键及点击走可靠通道，移动鼠标可以丢弃过时消息。画面通过 FFmpeg 采集及编码，优先尝试 NVENC、Quick Sync、AMF 或 VideoToolbox 等当前系统支持的硬件编码器，必要时退回 `libx264`。可用 `--encoder h264_nvenc` 等参数指定编码器。

当前版本面向已登录桌面的单屏使用。Windows 高权限窗口需要符合系统的输入权限，macOS 的屏幕录制和辅助功能授权由系统管理。

## 构建

```shell
go test ./...
go build ./cmd/lanremote
```

使用 Windows 和 PowerShell 构建包含应用图标的桌面版。

```powershell
.\scripts\build-windows.ps1 -Output dist/Linzhuo.exe
```

自建发布可使用 `cmd/linzhuo-release` 发放自己的更新签名密钥。将公钥传给构建脚本，私钥保存在本机用户目录中。

```powershell
$key = Join-Path $env:LOCALAPPDATA 'LinzhuoRelease/ed25519.pem'
$publicKey = go run ./cmd/linzhuo-release keygen -key $key
$version = '0.3.0'
$manifestURL = 'https://updates.example.org/linzhuo/updates/windows-amd64.json'
$artifactURL = "https://updates.example.org/linzhuo/downloads/Linzhuo-$version-windows-x64-setup.exe"
.\scripts\build-windows.ps1 -Version $version -Output dist/Linzhuo.exe -ManifestURL $manifestURL -PublicKey $publicKey
.\scripts\build-installer.ps1 -Version $version -PackageDir dist -OutputDirectory dist
go run ./cmd/linzhuo-release sign -key $key -version $version -artifact "dist/Linzhuo-$version-windows-x64-setup.exe" -url $artifactURL -notes "全新桌面界面、系统托盘与安装包静默更新" -out dist/windows-amd64.json
```

发布下个版本时沿用同一密钥，用 `public-key -key $key` 取回公钥。先上传新版安装包 `Linzhuo-$version-windows-x64-setup.exe`，再发布签名清单 `windows-amd64.json`。

构建 Windows 安装包时，先生成同版本的 `Linzhuo.exe`，再用 Inno Setup 编译安装程序。 [Inno Setup 下载](https://jrsoftware.org/inno-setup/downloads)

```powershell
.\scripts\build-installer.ps1 -Version $version -PackageDir dist -OutputDirectory dist
```

桌面版会先找 `Linzhuo.exe` 旁边的 `runtime/ffmpeg.exe`，再查找系统中已安装的 FFmpeg。项目代码使用 [MIT 许可证](LICENSE)。应用界面内嵌永乐简体常用版，字体按 [SIL OFL 1.1](assets/brand/OFL-Yongle.txt) 分发。 [永乐字体官网](https://yl.zj-ai.cn/)

官网源码在 `website/`。安装构建脚本所需的 Python 依赖后，运行 `./website/build.ps1` 生成 `dist/linzhuo-website/`，可部署到静态网页服务器。
