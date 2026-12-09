#!/usr/bin/env bash
# Non-root installer integration tests. All APT, dpkg and scheduler calls are fakes.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)

if [[ ${1:-} == --fixture ]]; then
    # shellcheck source=install.sh
    source "$here/install.sh"
    fixture=$2
    apt_dir=$fixture/etc/apt
    run_dir=$fixture/run
    os_release=$fixture/os-release
    apt_helper=$fixture/apt-helper
    key_sha=$(printf fixture-key | sha256sum | cut -d' ' -f1)
    if [[ -n ${TEST_HELPER:-} ]]; then
        cat >"$apt_helper" <<'HELPER'
#!/usr/bin/env bash
set -eu
[[ $1 == -o && $2 == Acquire::https::AllowRedirect=false && $3 == download-file ]]
[[ $4 == https://yl.zj-ai.cn/linzhuo/apt/linzhuo-archive-keyring.gpg && $6 == SHA256:* ]]
printf fixture-key >"$5"
HELPER
        chmod +x "$apt_helper"
    fi
    flock() { :; }
    id() { echo "${TEST_UID:-0}"; }
    dpkg() {
        if [[ $1 == --print-architecture ]]; then printf '%s\n' "${TEST_ARCH:-amd64}"; return; fi
        [[ $1 == --compare-versions && $3 == gt ]] || return 1
        [[ $2 > $4 ]]
    }
    dpkg-query() {
        if [[ ${!#} == unattended-upgrades ]]; then
            [[ -n ${TEST_UNATTENDED_INSTALLED:-} ]] && printf 'installed\n'
        else
            [[ -n ${TEST_INSTALLED:-} ]] && printf 'installed %s\n' "$TEST_INSTALLED"
        fi
    }
    apt-mark() { [[ $1 == showhold ]] && printf '%s\n' "${TEST_HOLD:-}"; }
    curl() {
        echo curl >>"$fixture/calls"
        while [[ $1 != -o ]]; do shift; done
        printf '%s' "${TEST_KEY:-fixture-key}" >"$2"
    }
    apt-cache() {
        case "$1" in
            madison) echo "   linzhuo | 0.9.6 | $repo $suite/main $arch Packages" ;;
            policy) echo "  Candidate: ${TEST_CANDIDATE:-0.9.6}" ;;
            *) return 1 ;;
        esac
    }
    apt-get() {
        printf 'apt-get %s\n' "$*" >>"$fixture/calls"
        case " $* " in
            *' update '*) [[ -z ${TEST_UPDATE_FAIL:-} ]] ;;
            *' --print-uris '*) printf "'%s/pool/l/linzhuo.deb' linzhuo.deb 123 SHA256:abcd\n" "${TEST_URI_BASE:-$repo}" ;;
            *' install '*) [[ -z ${TEST_INSTALL_FAIL:-} ]] ;;
            *) return 1 ;;
        esac
    }
    apt-config() {
        [[ $1 == shell ]]
        local key=${3##*::}
        if [[ $key == Unattended-Upgrade && -n ${TEST_PERIOD:-} ]]; then
            printf "V='%s'\n" "$TEST_PERIOD"
        elif [[ -e $apt_dir/apt.conf.d/00linzhuo-$key ]]; then
            echo "V='1'"
        fi
    }
    check_unattended_policy() {
        [[ -n ${TEST_POLICY:-} ]] && echo "$TEST_POLICY"
        return 0
    }
    systemctl() {
        if [[ $1 == is-enabled ]]; then echo "${TEST_TIMER:-enabled}"; return; fi
        [[ $1 == is-active && ${TEST_TIMER:-enabled} == enabled ]]
    }
    main
    exit
fi

root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
cases=0

fresh() {
    fixture=$(mktemp -d "$root/test.XXXXXXXX")
    mkdir -p "$fixture/etc/apt"/{apt.conf.d,sources.list.d,preferences.d} "$fixture/run/systemd/system"
    printf 'ID=%s\nVERSION_ID=%s\nVERSION_CODENAME=%s\n' "${1:-ubuntu}" "${2:-24.04}" "${3:-noble}" >"$fixture/os-release"
    printf 'APT::Periodic::RandomSleep "123";\n' >"$fixture/etc/apt/apt.conf.d/95admin"
    : >"$fixture/calls"
}
run_case() {
    local expect=$1 result=0
    shift
    env "$@" bash "$here/test-install.sh" --fixture "$fixture" >"$fixture/out" 2>&1 || result=$?
    if [[ $result -ne $expect ]]; then cat "$fixture/out" >&2; echo "Expected $expect, got $result" >&2; exit 1; fi
    grep -Fqx 'APT::Periodic::RandomSleep "123";' "$fixture/etc/apt/apt.conf.d/95admin"
    cases=$((cases+1))
}

for os in 'ubuntu 24.04 noble' 'ubuntu 26.04 resolute' 'debian 13 trixie'; do
    read -r distribution version suite <<<"$os"
    for arch in amd64 arm64; do
        fresh "$distribution" "$version" "$suite"
        run_case 0 "TEST_ARCH=$arch"
        source_file=$fixture/etc/apt/sources.list.d/linzhuo.sources
        grep -Fxq "Suites: $suite" "$source_file"
        grep -Fxq "Architectures: $arch" "$source_file"
        grep -Fxq "Signed-By: $fixture/etc/apt/keyrings/linzhuo-archive-keyring.gpg" "$source_file"
        grep -Fq "linzhuo:$arch=0.9.6" "$fixture/calls"
        grep -Fq "origin=Linzhuo,label=Linzhuo,codename=$suite,component=main,site=yl.zj-ai.cn" \
            "$fixture/etc/apt/apt.conf.d/52linzhuo-origins"
    done
done

fresh; run_case 0 TEST_INSTALLED=0.9.5
inode=$(ls -i "$fixture/etc/apt/sources.list.d/linzhuo.sources")
run_case 0 TEST_INSTALLED=0.9.6
[[ $(grep -c '^curl$' "$fixture/calls") == 1 && $(ls -i "$fixture/etc/apt/sources.list.d/linzhuo.sources") == "$inode" ]]

fresh; run_case 0 TEST_INSTALLED=9.9.9
if grep -Fq 'linzhuo:amd64=' "$fixture/calls"; then exit 1; fi
grep -Fq 'install unattended-upgrades' "$fixture/calls"
fresh; run_case 0 TEST_INSTALLED=0.9.5 TEST_UNATTENDED_INSTALLED=yes
grep -Fq 'install linzhuo:amd64=0.9.6' "$fixture/calls"
if grep -Fq unattended-upgrades "$fixture/calls"; then exit 1; fi
fresh; run_case 0 TEST_INSTALLED=9.9.9 TEST_UNATTENDED_INSTALLED=yes
if grep -Fq ' -y install ' "$fixture/calls"; then exit 1; fi
fresh; run_case 0 TEST_HELPER=yes
if grep -Fxq curl "$fixture/calls"; then exit 1; fi

fresh ubuntu 22.04 jammy; run_case 1
[[ ! -s $fixture/calls && ! -e $fixture/run/linzhuo-online-install.lock ]]
fresh linuxmint 24.04 noble; run_case 1
fresh; run_case 1 TEST_ARCH=i386
fresh; run_case 1 TEST_UID=1000
[[ ! -s $fixture/calls && ! -e $fixture/run/linzhuo-online-install.lock ]]

fresh
printf 'admin\n' >"$fixture/etc/apt/sources.list.d/linzhuo.sources"
run_case 1
grep -Fxq admin "$fixture/etc/apt/sources.list.d/linzhuo.sources"
[[ ! -s $fixture/calls ]]
fresh
echo 'deb https://yl.zj-ai.cn/linzhuo/apt noble main' >"$fixture/etc/apt/sources.list.d/custom.list"
run_case 1
[[ ! -s $fixture/calls ]]
fresh; run_case 1 TEST_KEY=wrong
[[ ! -e $fixture/etc/apt/keyrings/linzhuo-archive-keyring.gpg ]]

for fault in TEST_UPDATE_FAIL=yes TEST_URI_BASE=https://example.invalid TEST_CANDIDATE=8.8.8 TEST_HOLD=linzhuo; do
    fresh; run_case 1 "$fault"
    [[ ! -f $fixture/etc/apt/sources.list.d/linzhuo.sources && ! -f $fixture/etc/apt/keyrings/linzhuo-archive-keyring.gpg ]]
    if grep -Fq ' -y install ' "$fixture/calls"; then exit 1; fi
done
fresh; run_case 1 TEST_INSTALL_FAIL=yes
[[ -f $fixture/etc/apt/sources.list.d/linzhuo.sources && ! -f $fixture/etc/apt/apt.conf.d/52linzhuo-origins ]]
run_case 0
fresh; run_case 2 TEST_PERIOD=0
[[ ! -e $fixture/etc/apt/apt.conf.d/00linzhuo-Unattended-Upgrade ]]
grep -Fq 'Unattended-Upgrade=0' "$fixture/out"
fresh; run_case 0 TEST_PERIOD=7
[[ ! -e $fixture/etc/apt/apt.conf.d/00linzhuo-Unattended-Upgrade ]]
fresh; run_case 2 TEST_TIMER=masked
grep -Fq masked "$fixture/out"
fresh; run_case 2 TEST_POLICY='Unattended-Upgrade::Package-Blacklist'
grep -Fq 'Unattended-Upgrade::Package-Blacklist' "$fixture/out"
printf '%s installer cases passed.\n' "$cases"
