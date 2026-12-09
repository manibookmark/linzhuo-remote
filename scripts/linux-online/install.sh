#!/usr/bin/env bash
# Linzhuo's signed APT archive. Run the downloaded script with sudo bash.
set -euo pipefail
export LC_ALL=C

repo=https://yl.zj-ai.cn/linzhuo/apt
key_sha=6e06bd38056a22a7669ef6d52a11f9f9aa216c4ae49fff99ecae0a8e4471b248
apt_dir=/etc/apt
os_release=/etc/os-release
run_dir=/run
apt_helper=/usr/lib/apt/apt-helper
new_files=()
new_contents=()
policy_problems=()
work=
keep_files=false

die() { printf '邻桌：%s\n' "$*" >&2; exit 1; }
warn() { printf '邻桌：%s\n' "$*" >&2; }

detect_platform() {
    local ID='' VERSION_ID='' VERSION_CODENAME=''
    [[ -r $os_release ]] || die "无法读取 $os_release。"
    # shellcheck disable=SC1090
    . "$os_release"
    case "$ID/$VERSION_ID/$VERSION_CODENAME" in
        ubuntu/24.04/noble|ubuntu/26.04/resolute|debian/13/trixie) suite=$VERSION_CODENAME ;;
        *) die "不支持 $ID $VERSION_ID ($VERSION_CODENAME)。支持 Ubuntu 24.04/26.04 和 Debian 13。" ;;
    esac
    arch=$(dpkg --print-architecture)
    case "$arch" in amd64|arm64) ;; *) die "不支持 dpkg 架构 $arch。支持 amd64 和 arm64。" ;; esac
}

cleanup() {
    local status=$? i
    trap - EXIT
    if [[ $keep_files == false ]]; then
        for ((i=${#new_files[@]}-1; i>=0; i--)); do
            if [[ ! -L ${new_files[i]} ]] && cmp -s "${new_contents[i]}" "${new_files[i]}"; then
                rm -f -- "${new_files[i]}"
            fi
        done
    fi
    [[ -z $work ]] || rm -rf -- "$work"
    exit "$status"
}

# Publish only to an empty path or reuse the identical configuration.
check_target() {
    local content=$1 path=$2
    if [[ -e $path || -L $path ]]; then
        if [[ ! -f $path || -L $path ]] || ! cmp -s "$content" "$path"; then
            die "现有配置与要求不一致，已保留：$path。请核对后重试。"
        fi
    fi
}

publish() {
    local content=$1 path=$2 temp
    check_target "$content" "$path"
    [[ ! -f $path ]] || return 0
    temp=$(mktemp "$(dirname "$path")/.linzhuo.XXXXXXXX")
    if ! install -m 0644 "$content" "$temp" || ! ln -- "$temp" "$path"; then
        rm -f -- "$temp"
        die "无法创建 $path，已有文件不会被替换。"
    fi
    rm -f -- "$temp"
    new_contents+=("$content"); new_files+=("$path")
}

setting() {
    # Strip apt-config shell's delimiters without evaluating configuration.
    local text
    text=$(apt-config shell V "$1")
    text=${text#V=\'}
    printf '%s' "${text%\'}"
}

prepare_repo() {
    local key=$apt_dir/keyrings/linzhuo-archive-keyring.gpg
    local source=$apt_dir/sources.list.d/linzhuo.sources
    local pins=$apt_dir/preferences.d/linzhuo file
    origin_pattern="origin=Linzhuo,label=Linzhuo,codename=$suite,component=main,site=yl.zj-ai.cn"
    cat >"$work/source" <<EOF
Types: deb
URIs: $repo
Suites: $suite
Components: main
Architectures: $arch
Signed-By: $key
EOF
    # The archive provides only this application; existing system repositories
    # supply its dependencies. Also check the URL APT selects before installing.
    cat >"$work/pins" <<EOF
Package: linzhuo
Pin: release o=Linzhuo,l=Linzhuo,n=$suite,c=main
Pin-Priority: 500

Package: linzhuo
Pin: version *
Pin-Priority: -1

Package: *
Pin: release o=Linzhuo,l=Linzhuo,n=$suite,c=main
Pin-Priority: -1
EOF
    printf 'Unattended-Upgrade::Origins-Pattern { "%s"; };\n' "$origin_pattern" >"$work/origins"
    check_target "$work/source" "$source"
    check_target "$work/pins" "$pins"
    check_target "$work/origins" "$apt_dir/apt.conf.d/52linzhuo-origins"
    for file in "$apt_dir"/sources.list "$apt_dir"/sources.list.d/*.sources "$apt_dir"/sources.list.d/*.list; do
        [[ -f $file && $file != "$source" ]] || continue
        if awk '!/^[[:space:]]*#/ && /https?:\/\/yl[.]zj-ai[.]cn\/linzhuo\/apt(\/|[[:space:]]|$)/ {found=1} END {exit !found}' "$file"; then
            die "邻桌源已在 $file 配置。请核对现有设置，避免重复或相互冲突的签名策略。"
        fi
    done

    if [[ -f $key && ! -L $key ]]; then
        cp -- "$key" "$work/key"
    else
        [[ ! -L $key && ! -e $key ]] || die "现有密钥路径异常：$key。"
        if [[ -x $apt_helper ]]; then
            "$apt_helper" -o Acquire::https::AllowRedirect=false download-file \
                "$repo/linzhuo-archive-keyring.gpg" "$work/key" "SHA256:$key_sha"
        else
            curl --fail --show-error --silent --proto '=https' --tlsv1.2 --retry 2 \
                --connect-timeout 15 --max-time 90 -o "$work/key" "$repo/linzhuo-archive-keyring.gpg"
        fi
    fi
    (cd "$work" && printf '%s  key\n' "$key_sha" | sha256sum --check --status) ||
        die "APT 公钥的 SHA-256 校验失败，已停止安装。"
    for file in "$apt_dir/keyrings" "$apt_dir/preferences.d" "$apt_dir/sources.list.d" "$apt_dir/apt.conf.d"; do
        [[ -d $file ]] || install -d -m 0755 "$file"
    done
    publish "$work/key" "$key"
    publish "$work/pins" "$pins"
    publish "$work/source" "$source"
}

install_packages() {
    local package="linzhuo:$arch" candidate installed remote uri installed_status
    local packages=()
    local apt_options=(-o DPkg::Lock::Timeout=60 -o APT::Get::AllowUnauthenticated=false)
    apt-get "${apt_options[@]}" -o APT::Update::Error-Mode=any update
    remote=$(apt-cache madison "$package" | awk -F '|' -v url="$repo" -v suite="$suite/main" -v arch="$arch" '
        { version=$2; gsub(/^[ \t]+|[ \t]+$/, "", version); n=split($3, fields, /[ \t]+/);
          for (i=1; i+2<=n; i++) if ((fields[i]==url || fields[i]==url "/") && fields[i+1]==suite && fields[i+2]==arch && !found) { print version; found=1 } }')
    [[ -n $remote ]] || die "已签名的软件源未提供 $suite / $arch 的邻桌。"
    candidate=$(apt-cache policy "$package" | awk '$1=="Candidate:" {print $2}')
    installed_status=$(dpkg-query -W -f='${db:Status-Status} ${Version}' "$package" 2>/dev/null) || installed_status=
    installed=
    if [[ $installed_status == installed\ * ]]; then installed=${installed_status#installed }; fi
    if [[ -n $installed ]] && dpkg --compare-versions "$installed" gt "$remote"; then
        warn "已安装 $installed，高于源中的 $remote，保留本机版本。"
    else
        [[ $candidate == "$remote" ]] || die "APT 候选版本 $candidate 与邻桌源版本 $remote 不一致。请核对现有 APT 优先级。"
        uri=$(apt-get --print-uris download "$package=$candidate" | awk -F "'" '/^\047/ {print $2}')
        [[ $uri == "$repo/pool/"* && $uri != *$'\n'* ]] || die "APT 为 $package 选择了其他下载地址，已停止安装：$uri"
        packages+=("$package=$candidate")
    fi
    apt-mark showhold >"$work/holds"
    if grep -Fxq -e linzhuo -e "$package" "$work/holds"; then
        die "管理员已锁定 linzhuo 软件包。请确认 hold 策略后重试。"
    fi
    installed_status=$(dpkg-query -W -f='${db:Status-Status}' unattended-upgrades 2>/dev/null) || installed_status=
    if [[ $installed_status != installed ]]; then packages+=(unattended-upgrades); fi
    # Once dpkg starts, leave the verified archive available to repair or retry.
    keep_files=true
    if ((${#packages[@]})); then
        DEBIAN_FRONTEND=noninteractive apt-get "${apt_options[@]}" --no-remove -y install "${packages[@]}"
    fi
}

check_unattended_policy() {
    # unattended-upgrades uses Python re.match on each package whitelist/blacklist entry.
    /usr/bin/python3 - "$origin_pattern" <<'PY'
import re
import sys
import apt_pkg
apt_pkg.init_config()
def options(suffix):
    return apt_pkg.config.value_list("Unattended-Upgrade::" + suffix)
if sys.argv[1] not in options("Origins-Pattern"):
    print("APT 最终配置中未启用邻桌来源")
if any(re.match(pattern, "linzhuo") for pattern in options("Package-Blacklist")):
    print("Unattended-Upgrade::Package-Blacklist 排除了邻桌")
allowed = options("Package-Whitelist")
if allowed and not any(re.match(pattern, "linzhuo") for pattern in allowed):
    print("Unattended-Upgrade::Package-Whitelist 未允许邻桌")
PY
}

configure_updates() {
    local item file value timer status report
    publish "$work/origins" "$apt_dir/apt.conf.d/52linzhuo-origins"
    for item in Update-Package-Lists Unattended-Upgrade; do
        file="$apt_dir/apt.conf.d/00linzhuo-$item"
        value=$(setting "APT::Periodic::$item")
        if [[ -z $value || -e $file || -L $file ]]; then
            printf 'APT::Periodic::%s "1";\n' "$item" >"$work/$item"
            publish "$work/$item" "$file"
        fi
    done
    for item in Enable Update-Package-Lists Unattended-Upgrade; do
        value=$(setting "APT::Periodic::$item")
        case "${value,,}" in 0|0s|0m|0h|0d|false|no|off|never) policy_problems+=("APT::Periodic::$item=$value") ;; esac
    done
    if report=$(check_unattended_policy); then
        [[ -z $report ]] || policy_problems+=("$report")
    else
        policy_problems+=("无法读取无人值守更新的有效来源或包过滤规则")
    fi
    if [[ -d $run_dir/systemd/system ]]; then
        for timer in apt-daily.timer apt-daily-upgrade.timer; do
            status=$(systemctl is-enabled "$timer" 2>/dev/null) || :
            case "$status" in enabled|enabled-runtime) ;; *) policy_problems+=("$timer 状态为 ${status:-未发现}") ;; esac
            systemctl is-active --quiet "$timer" || policy_problems+=("$timer 未在运行")
        done
    elif [[ ! -x /etc/cron.daily/apt-compat ]] || ! pgrep -x 'cron|crond' >/dev/null 2>&1; then
        policy_problems+=("未检测到正在运行的 systemd APT 定时器或 cron 调度器")
    fi
    if ((${#policy_problems[@]})); then
        warn "邻桌已安装。以下现有策略需要管理员核对，自动更新尚未确认启用："
        printf '  %s\n' "${policy_problems[@]}" >&2
        return 2
    fi
    printf '邻桌已安装。APT 将按本机计划从签名源检查更新。\n'
}

main() {
    (($# == 0)) || die "用法：sudo bash install.sh"
    detect_platform
    [[ $(id -u) == 0 ]] || die "请用 sudo bash install.sh 运行。"
    umask 022
    exec 9>"$run_dir/linzhuo-online-install.lock"
    flock -w 60 9 || die "另一个邻桌安装任务正在运行，请稍后重试。"
    work=$(mktemp -d)
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    prepare_repo
    install_packages
    configure_updates
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then main "$@"; fi
