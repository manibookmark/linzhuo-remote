# Windows 联网安装器

同一个 32 位安装器为 Windows 7 SP1 x86、Windows 7 SP1 x64 和可运行 x64 应用的 Windows 10/11 选择对应的官方安装包。下载使用 HTTPS，安装器在启动子进程前核对 SHA-256。子安装器负责安装、升级和卸载。

## 构建与验证

在项目根目录运行 `./scripts/windows-online/build.ps1`。构建需要 Inno Setup 6.7.4，支持通过 `-CompilerPath` 指定 `ISCC.exe`。默认产物是 `dist/windows-online/Linzhuo-0.9.6-windows-online-setup.exe`。

普通版单独发版时传入 `-DesktopVersion` 和 `-DesktopHash`。Win7 单独发版时传入 `-Win7Version`、`-Win7x86Hash` 和 `-Win7x64Hash`。同批发版时一并传入。哈希使用正式 EXE 的 SHA-256。

将 `/DOWNLOADONLY="C:\已有的验证目录"` 传给联网安装器，可验证本机自动选包并保存安装包。仅在此模式下可追加 `/TESTPLATFORM=6.1.1,x86`、`/TESTPLATFORM=6.1.1,x64` 或 `/TESTPLATFORM=10.0.0,x64`，从同一台机器验证三种分流。`/VERYSILENT /SUPPRESSMSGBOXES /LOG="C:\已有的验证目录\setup.log"` 可用于无人值守核验。成功返回 0，校验失败返回非零值。

制作 Win7 完整更新包时，按[兼容版构建说明](../windows7-update/BUILD.md)准备基础包和兼容工具链。签名密钥留在发布机，安装包仅嵌入验证公钥。最初的 Win7 预览版需先用联网安装器或同位数完整包覆盖安装一次。

## 发布顺序

1. 先上传各通道的正式 EXE，从公开 HTTPS 地址下载并与本地的 SHA-256 核对。联网安装器引用的文件位于 `/linzhuo/downloads/`，文件名分别为 `Linzhuo-<DesktopVersion>-windows-x64-setup.exe` 和 `Linzhuo-<Win7Version>-win7-SP1-<x86或x64>-setup.exe`。
2. 用 `cmd/linzhuo-release sign` 和对应通道的现有签名密钥，对已核验的 EXE 生成并发布更新清单。普通桌面版使用 `windows-amd64.json`，服务使用 `windows-amd64-service.json` 和服务 EXE，Win7 使用 `windows7-x86.json`、`windows7-x64.json`。每个清单指向自己通道的完整安装包或服务程序。各通道可独立发布。
3. 按这批正式包的版本及哈希构建联网安装器，测试三条下载路径，上传并回读核验后更新首页下载链接。如果只更新了 Win7，联网安装器文件名中的桌面版本号会相同，可使用按批次区分的下载目录来保留旧链接。
