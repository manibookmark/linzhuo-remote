# 邻桌 APT 发布刷新

`refresh.py` 在 Linux 镜像源站运行，需要 Python 3.9+、python3-cryptography、GNU coreutils、dpkg-deb、GnuPG 和 gpgv。镜像同步任务先写入正式桌面签名清单、SHA256SUMS.txt 和同版本 amd64、arm64 两个 DEB。APT 刷新只从本地镜像复制这两个已发布的文件。

```sh
python3 /usr/local/libexec/linzhuo-apt/refresh.py \
  --mirror-root /srv/linzhuo --repo /srv/linzhuo/apt \
  --gnupghome /var/lib/linzhuo-apt/gnupg \
  --fingerprint FFC2E732CAA40465778299AD58AA2777DEC9B20B
```

由发布机的定时服务以专用账户运行该命令。账户需要读取镜像、写入 APT 仓库，并使用指定主指纹下的签名子密钥。GnuPG 私有目录放在站点目录之外。若 GitHub 对匿名 API 限流，可给服务设置只读 `GITHUB_TOKEN`。命令只向 GitHub 官方 API 发送该令牌。

发布版本来自现有桌面 Ed25519 签名清单。脚本核对 GitHub 对应稳定版资产、镜像清单和 DEB 内容，再为 noble、resolute、trixie 同步生成 amd64、arm64 索引。完整签名和验证通过后，单次原子替换 `dists`。初始签名公钥位于 `linzhuo-archive-keyring.gpg`。密钥更新需要协调客户端 keyring 和源站公钥的更换。

相同版本且内容一致时，索引在到期前七天进入重签窗口，每次签名有效三十天。GitHub 暂时不可用时，仅能延长已经发布、签名和哈希均能验证、且版本仍与本地正式签名清单一致的仓库。新版本、同版本改包、降级或缺少任一架构都不能通过这条回退路径。命令返回非零时，服务应记录错误并在下次调度重试，原先的仓库继续服务。

三个系统代号共用 `pool` 与不可变的 `by-hash` 文件，旧索引引用的文件持续可用。复制媒体时在文件系统支持的情况下使用写时复制。用 `du -sh /srv/linzhuo/apt/{pool,by-hash,.snapshots}` 监控占用。每个版本最多增加两份 DEB 的内容，旧包的保留范围由管理员根据客户端更新周期和空间决定。

在 Linux 上运行 `python3 -m unittest discover -s scripts/linux-apt -p 'test_*.py'`。测试使用临时 GPG 密钥、DEB 和 APT 配置，不连接生产仓库。
