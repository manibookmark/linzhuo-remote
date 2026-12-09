#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C DEBIAN_FRONTEND=noninteractive

# This test installs, downgrades and updates real packages. Only run it in
# a fresh Docker container, with the QA scripts mounted separately from /etc.
if [[ ! -f /.dockerenv || $(id -u) != 0 || ! -f /qa/install.sh || $# != 2 ]]; then
    echo 'Run the release QA workflow with a disposable distribution container.' >&2
    exit 1
fi
. /etc/os-release
arch=$(dpkg --print-architecture)
[[ "$ID:$VERSION_ID" == "$1" && "$arch" == "$2" ]]
case "$arch/$(uname -m)" in
    amd64/x86_64) old_sha=65d787cea50455ed311af9cf4185fb52389aca3498b5645c96ec6070fecf8b9a ;;
    arm64/aarch64) old_sha=9aedbac3fa80b7af54a5e48fe5cf6fd973fe235cd95d3c9fc6aaffadef7f4569 ;;
    *) echo "Unexpected architecture: $arch / $(uname -m)" >&2; exit 1 ;;
esac
test -z "$(dpkg-query -W -f='${db:Status-Status}' linzhuo 2>/dev/null || true)"

work=$(mktemp -d)
cd "$work"
apt-get -o Acquire::Retries=3 update
apt-get install -y --no-install-recommends ca-certificates curl gpgv cron
# Docker images do not boot systemd. Use a real cron daemon for images that
# provide apt-compat and run unattended-upgrade itself for deterministic QA.
start-stop-daemon --start --oknodo --exec /usr/sbin/cron
mirror=https://yl.zj-ai.cn/linzhuo
fetch() { curl -fsSL --proto '=https' --retry 3 --connect-timeout 20 --max-time 300 -o "$2" "$1"; }
fetch "$mirror/downloads/linzhuo-linux-install.sh" linzhuo-linux-install.sh
cmp /qa/install.sh linzhuo-linux-install.sh
sha256sum linzhuo-linux-install.sh

# Keep an administrator's independent origin and blacklist throughout setup.
admin=/etc/apt/apt.conf.d/99qa-admin
cat >"$admin" <<'EOF'
Unattended-Upgrade::Origins-Pattern { "origin=ExampleAdminArchive"; };
Unattended-Upgrade::Package-Blacklist { "^example-admin-excluded$"; };
EOF
sha256sum "$admin" > admin.sha256

install_online() {
    local rc=0
    bash ./linzhuo-linux-install.sh 2>&1 | tee install.log || rc=${PIPESTATUS[0]}
    if [[ $rc == 2 && ! -d /run/systemd/system && ! -x /etc/cron.daily/apt-compat ]]; then
        grep -Fq 'apt-compat' install.log
        echo 'This image has no APT timer backend; exercising actual unattended-upgrade directly.'
    else
        test "$rc" = 0
    fi
}

echo '== Fresh public installation =='
install_online
release=$(python3 - "$VERSION_CODENAME" "$arch" <<'PY'
import sys
import apt
candidate = apt.Cache()["linzhuo"].candidate
suite, arch = sys.argv[1:]
assert candidate.architecture == arch
assert any(o.trusted and o.origin == "Linzhuo" and o.label == "Linzhuo" and
           o.archive == suite and o.component == "main" and o.site == "yl.zj-ai.cn"
           for o in candidate.origins), candidate.origins
assert candidate.uri.startswith("https://yl.zj-ai.cn/linzhuo/apt/pool/"), candidate.uri
print(candidate.version)
PY
)
installed_version() { dpkg-query -W -f='${Version}' linzhuo; }
test "$(installed_version)" = "$release"
dpkg --compare-versions "$release" gt 0.9.5
key=/etc/apt/keyrings/linzhuo-archive-keyring.gpg
src=/etc/apt/sources.list.d/linzhuo.sources
grep -Fxq "Signed-By: $key" "$src"
gpgv --keyring "$key" "/var/lib/apt/lists/yl.zj-ai.cn_linzhuo_apt_dists_${VERSION_CODENAME}_InRelease"
apt-cache policy linzhuo
apt-config dump > effective-apt.conf
grep -Fq "origin=Linzhuo,label=Linzhuo,codename=$VERSION_CODENAME,component=main,site=yl.zj-ai.cn" effective-apt.conf
grep -Fq 'origin=ExampleAdminArchive' effective-apt.conf
grep -Fq '^example-admin-excluded$' effective-apt.conf
grep -Eq '^APT::Periodic::Update-Package-Lists "[1-9][0-9]*";' effective-apt.conf
grep -Eq '^APT::Periodic::Unattended-Upgrade "[1-9][0-9]*";' effective-apt.conf
lanremote --help > /dev/null

echo '== Idempotent install =='
sha256sum "$key" "$src" /etc/apt/preferences.d/linzhuo /etc/apt/apt.conf.d/*linzhuo* > installer.sha256
install_online
sha256sum -c installer.sha256
sha256sum -c admin.sha256
test "$(installed_version)" = "$release"
apt-config dump > repeated-apt.conf
cmp effective-apt.conf repeated-apt.conf

echo '== Upgrade a previous official release unattended =='
asset="Linzhuo-0.9.5-linux-$arch.deb"
fetch "https://github.com/manibookmark/linzhuo-remote/releases/download/v0.9.5/$asset" "$asset"
printf '%s  %s\n' "$old_sha" "$asset" | sha256sum -c -
apt-get -y --allow-downgrades install "./$asset"
test "$(installed_version)" = 0.9.5
test "$(apt-cache policy linzhuo | awk '$1 == "Candidate:" { print $2 }')" = "$release"
# Scope this QA run to linzhuo; retain the installer's real allowed origins.
cat >/etc/apt/apt.conf.d/99qa-scope <<'EOF'
Unattended-Upgrade::Package-Whitelist { "^linzhuo$"; };
Unattended-Upgrade::Package-Whitelist-Strict "true";
EOF
unattended-upgrade --dry-run --verbose 2>&1 | tee dry-run.log
grep -Eq 'Packages that (may|will) be upgraded:.*[[:space:]]linzhuo(:[^[:space:]]+)?([[:space:]]|$)' dry-run.log
test "$(installed_version)" = 0.9.5
unattended-upgrade --verbose
test "$(installed_version)" = "$release"
sha256sum -c admin.sha256
lanremote --help > /dev/null

echo '== Preserve administrator opt-out =='
disabled=/etc/apt/apt.conf.d/99qa-disabled
echo 'APT::Periodic::Unattended-Upgrade "0";' > "$disabled"
sha256sum "$disabled" > disabled.sha256
rc=0
bash ./linzhuo-linux-install.sh 2>&1 | tee disabled.log || rc=${PIPESTATUS[0]}
test "$rc" = 2
grep -Fq 'APT::Periodic::Unattended-Upgrade=0' disabled.log
sha256sum -c disabled.sha256
sha256sum -c admin.sha256
test "$(installed_version)" = "$release"
printf 'PASS %s %s %s: fresh install, idempotence, 0.9.5 -> %s unattended, admin opt-out\n' "$ID" "$VERSION_ID" "$arch" "$release"
