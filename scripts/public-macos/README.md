# 邻桌 macOS 离线媒体源码

公开安装包保留正式版 0.9.5 的签名应用和普通更新源。文件夹中的三个源码归档分别对应 FFmpeg 9.1、x264 和 Opus 1.5.2。随包提供了编译脚本、每个架构的配置日志和系统工具版本。应用通过命令行运行 FFmpeg。

在 Apple 芯片和 Intel Mac 上分别安装 Xcode 命令行工具、GNU Make 和 pkg-config，Intel 构建还需要 NASM。使用生成包时的工具版本可查阅相应架构的 BUILD 文件。在已经准备完整源码的目录运行下列命令可离线构建该架构。

~~~sh
bash build-media.sh "$PWD" "$PWD/work" "$PWD/slice"
~~~

Apple VideoToolbox 或 libx264 提供 H.264，Opus 提供音频编码。两种架构均以 macOS 12.0 为最低版本。共享 FFmpeg 安装到 /Library/Application Support/Linzhuo/runtime/ffmpeg，普通应用更新保留这一文件。让 Mac 接收远端麦克风需要可选虚拟音频设备，BlackHole 2ch 可由用户从原厂网站单独取得，[获取 BlackHole](https://existential.audio/blackhole/)。

FFmpeg 和 x264 构建遵循 GNU GPL，Opus 使用 BSD 风格授权。完整许可证在各源码归档内。FFmpeg、x264 和 Opus 的出处及 SHA-256 在 build-media.sh 中列出。

