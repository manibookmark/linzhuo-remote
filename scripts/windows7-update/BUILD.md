# Windows 7 SP1 兼容版完整安装包

使用 PowerShell、Inno Setup 6.7.4（含简体中文语言文件）、InnoUnp 2.72.0 和 go-legacy-win7 1.26.11-1。将 0.9.5-r1 的两个基准安装包放在同一目录，构建脚本会核对其发布时的 SHA-256。[32 位基准包](https://yl.zj-ai.cn/linzhuo/downloads/offline/0.9.5-r1/Linzhuo-windows7-SP1-x86-preview-public-offline-setup.exe) · [64 位基准包](https://yl.zj-ai.cn/linzhuo/downloads/offline/0.9.5-r1/Linzhuo-windows7-SP1-x64-preview-public-offline-setup.exe)

在仓库根目录运行下列命令，将工具和输入目录替换为本机实际路径。两个架构的安装文件输出到 `dist/windows-online`。

```powershell
$version = '2026.12.10'
$publicKey = '7HzmhT46zRLVvVaLSyDqEh26YB3S+4AxDzEuhc/THR4='
./scripts/windows7-update/build-helpers.ps1 -Win7Go 'C:/tools/go-legacy-win7/bin/go.exe' -Version $version -PublicKey $publicKey
./scripts/windows7-update/build.ps1 -Version $version -BaseDirectory 'C:/build/public-offline' -InnoUnp 'C:/tools/innounp.exe' -CompilerPath 'C:/tools/Inno Setup 6/ISCC.exe'
```

基础包中的应用目录提供邻桌核心、Electron、媒体组件、对应源码与许可证。构建脚本替换主控窗口脚本与使用说明，加入同位数的 `win7-update.exe` 后重新打包。安装器沿用原有的架构标识、AppId 和默认目录，升级时保留原安装位置及用户配置。启动参数 `/WIN7UPDATE` 供更新程序在完成安装后重新打开邻桌。普通的静默部署会直接结束。
