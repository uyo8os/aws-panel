#!/usr/bin/env bash
set -euo pipefail
umask 077

readonly releases=https://github.com/uyo8os/aws-panel/releases
readonly panel_user=aws-panel
readonly prefix=/opt/aws-panel config_dir=/etc/aws-panel data_dir=/var/lib/aws-panel
readonly log_dir=/var/log/aws-panel unit_dir=/etc/systemd/system
readonly launcher=/usr/local/sbin/aws-panel-deploy lock_dir=/run/aws-panel-deploy
readonly app_unit=aws-panel.service pg_unit=aws-panel-postgres.service redis_unit=aws-panel-redis.service
readonly http_port=2087 pg_port=55432 redis_port=56379
readonly pg_data=$data_dir/postgres config=$config_dir/aws-panel.yaml
readonly marker=$config_dir/.managed complete=$config_dir/.installed
readonly keyring=$data_dir/keys/keyring.json
readonly manager=$prefix/aws-panel-deploy binary=$prefix/aws-panel
readonly -a backend=(
    AWS_PANEL_DB_HOST=127.0.0.1 "AWS_PANEL_DB_PORT=$pg_port"
    AWS_PANEL_DB_NAME=aws_panel AWS_PANEL_DB_USER=aws_panel
    "AWS_PANEL_DB_PASSWORD_FILE=$config_dir/database.password"
    "AWS_PANEL_REDIS_ADDRESS=127.0.0.1:$redis_port"
    "AWS_PANEL_REDIS_PASSWORD_FILE=$config_dir/redis.password"
    "AWS_PANEL_KEYRING_FILE=$keyring"
)
readonly -a directories=("$prefix" "$config_dir" "$data_dir" "$log_dir")
readonly -a units=("$app_unit" "$pg_unit" "$redis_unit")
work=''
pg_init=''
pg_bin=''
target=''
backup=''

fail() { printf 'aws-panel-deploy: %s\n' "$*" >&2; exit 1; }

usage() {
    cat <<'USAGE'
Usage (run as root on Debian or Ubuntu with systemd):
  aws-panel-deploy install [vX.Y.Z]
  aws-panel-deploy upgrade [vX.Y.Z]
  aws-panel-deploy uninstall --yes

Install and upgrade default to the latest stable GitHub Release. Uninstall
deletes the managed services, binaries, databases, configuration and backups.
USAGE
}

cleanup() {
    if [[ -n $work ]]; then rm -rf -- "$work"; fi
    if [[ -n $pg_init ]]; then rm -rf -- "$pg_init"; fi
}

managed() {
    [[ ! -L $config_dir && -f $marker && ! -L $marker && $(<"$marker") == aws-panel-binary-v1 ]]
}

new_install_paths() {
    local path
    for path in "${directories[@]}" "$launcher" "${units[@]/#/$unit_dir/}"; do
        [[ ! -e $path && ! -L $path ]] || fail "Existing path is outside this installer's control: $path"
    done
    if getent passwd "$panel_user" >/dev/null || getent group "$panel_user" >/dev/null; then
        fail "The account or group $panel_user already exists."
    fi
}

install_dependencies() {
    local package
    local -a missing=()
    for package in ca-certificates curl openssl postgresql redis-server tzdata; do
        if [[ $(dpkg-query -W -f='${db:Status-Status}' "$package" 2>/dev/null) != installed ]]; then
            missing+=("$package")
        fi
    done
    if (( ${#missing[@]} )); then
        apt-get update
        DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${missing[@]}"
    fi
}

fetch() {
    curl --fail --silent --show-error --location --retry 2 --connect-timeout 10 \
        --proto '=https' --proto-redir '=https' "$@"
}

program_tag() {
    local info
    info=$("$1" version) || return
    [[ $info =~ ^AWS\ Panel\ ([0-9]+\.[0-9]+\.[0-9]+)\ \( ]] || return 1
    printf 'v%s\n' "${BASH_REMATCH[1]}"
}

download_release() {
    local arch url archive digest expected latest
    case $(uname -m) in
        x86_64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) fail 'Supported architectures are x86_64 and ARM64.' ;;
    esac
    target=$1
    if [[ -z $target ]]; then
        latest=$(fetch --output /dev/null --write-out '%{url_effective}' "$releases/latest")
        target=${latest##*/}
    fi
    [[ $target =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "Invalid stable release tag: $target"
    url=$releases/download/$target
    archive=aws-panel_linux_$arch.tar.gz
    fetch --output "$work/SHA256SUMS" "$url/SHA256SUMS"
    fetch --output "$work/$archive" "$url/$archive"
    expected=$(awk -v archive="$archive" '$2 == archive { print $1 }' "$work/SHA256SUMS")
    [[ $expected =~ ^[[:xdigit:]]{64}$ ]] || fail "Missing or invalid checksum for $archive."
    digest=$(sha256sum "$work/$archive")
    [[ ${digest%% *} == "${expected,,}" ]] || fail "Checksum mismatch for $archive."
    tar -xOzf "$work/$archive" ./aws-panel > "$work/aws-panel"
    tar -xOzf "$work/$archive" ./aws-panel-deploy > "$work/aws-panel-deploy"
    chmod 0755 "$work/aws-panel"
    [[ $(program_tag "$work/aws-panel") == "$target" ]] || fail "Downloaded binary does not match $target."
}

prepare_layout() {
    if ! managed; then
        install -d -m 0755 "$config_dir"
        printf 'aws-panel-binary-v1\n' > "$marker"
    fi
    if ! id -u "$panel_user" >/dev/null 2>&1; then
        if ! getent group "$panel_user" >/dev/null; then groupadd --system "$panel_user"; fi
        useradd --system --gid "$panel_user" --home-dir "$data_dir" --no-create-home \
            --shell /usr/sbin/nologin "$panel_user"
    fi
    install -d -m 0755 "$prefix"
    install -d -m 0711 "$data_dir"
    install -d -m 0700 -o "$panel_user" -g "$panel_user" "$data_dir/keys"
    install -d -m 0700 -o redis -g redis "$data_dir/redis"
    install -d -m 0700 "$data_dir/backups"
    install -d -m 0711 "$log_dir"
    if [[ ! -e $log_dir/app.log ]]; then
        install -m 0600 -o "$panel_user" -g "$panel_user" /dev/null "$log_dir/app.log"
    fi
    if [[ ! -e $log_dir/postgres.log ]]; then
        install -m 0600 -o postgres -g postgres /dev/null "$log_dir/postgres.log"
    fi
    if [[ ! -e $log_dir/redis.log ]]; then
        install -m 0600 -o redis -g redis /dev/null "$log_dir/redis.log"
    fi
}

locate_postgres() {
    local major initdb
    if [[ -s $pg_data/PG_VERSION ]]; then
        major=$(<"$pg_data/PG_VERSION")
        [[ $major =~ ^[0-9]+$ ]] || fail 'Invalid PostgreSQL cluster version.'
        pg_bin=/usr/lib/postgresql/$major/bin
    else
        local -a installed=(/usr/lib/postgresql/*/bin/initdb)
        [[ -x ${installed[0]} ]] || fail 'PostgreSQL server binaries are unavailable.'
        initdb=$(printf '%s\n' "${installed[@]}" | sort -V | tail -n 1)
        pg_bin=${initdb%/*}
    fi
    [[ -x $pg_bin/postgres && -x $pg_bin/psql ]] || fail "PostgreSQL binaries are missing at $pg_bin."
}

prepare_postgres() {
    locate_postgres
    if [[ ! -f $pg_data/PG_VERSION ]]; then
        [[ ! -e $pg_data && ! -L $pg_data ]] || fail "Existing cluster directory requires inspection: $pg_data"
        pg_init=$(mktemp -d "$data_dir/.postgres-init-XXXXXX")
        chown postgres:postgres "$pg_init"
        runuser -u postgres -- "$pg_bin/initdb" --pgdata="$pg_init" --username=postgres \
            --auth-local=peer --auth-host=scram-sha-256 --encoding=UTF8 --no-locale
        mv -T -- "$pg_init" "$pg_data"
        pg_init=
    fi
}

ensure_secret() {
    local file=$1 group=$2 mode=$3
    if [[ ! -e $file ]]; then
        openssl rand -hex 24 > "$work/secret"
        install -m "$mode" -g "$group" "$work/secret" "$file"
        rm -- "$work/secret"
    fi
    [[ $(<"$file") =~ ^[0-9a-f]{48}$ ]] || fail "Invalid installer credential file: $file"
}

write_configuration() {
    ensure_secret "$config_dir/database.password" "$panel_user" 0640
    ensure_secret "$config_dir/migration.password" root 0600
    ensure_secret "$config_dir/redis.password" "$panel_user" 0640
    if [[ ! -f $config ]]; then
        cat > "$config" <<YAML
# Managed database, Redis and keyring settings are loaded from backend.env.
http:
  address: 0.0.0.0:$http_port
  trusted_proxies: []
auth:
  public_url: auto
cloud:
  writes_enabled: false
YAML
        chgrp "$panel_user" "$config"
        chmod 0640 "$config"
    fi
    printf '%s\n' "${backend[@]}" > "$work/backend.env"
    install -m 0644 "$work/backend.env" "$config_dir/backend.env"
    cat > "$work/redis.conf" <<REDIS
bind 127.0.0.1
protected-mode yes
port $redis_port
daemonize no
dir $data_dir/redis
appendonly yes
maxmemory-policy noeviction
requirepass $(<"$config_dir/redis.password")
REDIS
    install -g redis -m 0640 "$work/redis.conf" "$config_dir/redis.conf"
}

write_units() {
    cat > "$work/$pg_unit" <<UNIT
[Unit]
Description=AWS Panel PostgreSQL

[Service]
Type=exec
User=postgres
Group=postgres
ExecStart=$pg_bin/postgres -D $pg_data -k $pg_data -h 127.0.0.1 -p $pg_port -c timezone=Asia/Shanghai -c log_timezone=Asia/Shanghai
Restart=on-failure
RestartSec=3
KillSignal=SIGINT
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=$pg_data
ReadWritePaths=$log_dir/postgres.log
StandardOutput=append:$log_dir/postgres.log
StandardError=inherit
UNIT
    cat > "$work/$redis_unit" <<UNIT
[Unit]
Description=AWS Panel Redis

[Service]
Type=exec
User=redis
Group=redis
ExecStart=/usr/bin/redis-server $config_dir/redis.conf
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=$data_dir/redis
ReadWritePaths=$log_dir/redis.log
StandardOutput=append:$log_dir/redis.log
StandardError=inherit
UNIT
    cat > "$work/$app_unit" <<UNIT
[Unit]
Description=AWS Panel
Requires=$pg_unit $redis_unit
After=$pg_unit $redis_unit network-online.target
Wants=network-online.target

[Service]
Type=exec
User=$panel_user
Group=$panel_user
EnvironmentFile=$config_dir/backend.env
ExecStart=$binary --config $config run
Restart=on-failure
RestartSec=5
TimeoutStopSec=40
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=$log_dir/app.log
StandardOutput=append:$log_dir/app.log
StandardError=inherit

[Install]
WantedBy=multi-user.target
UNIT
    local unit
    for unit in "${units[@]}"; do install -m 0644 "$work/$unit" "$unit_dir/$unit"; done
    systemctl daemon-reload
}

pg() {
    local tool=$1
    shift
    runuser -u postgres -- "$pg_bin/$tool" -h "$pg_data" -p "$pg_port" -U postgres "$@"
}

redis_ready() {
    [[ $(REDISCLI_AUTH=$(<"$config_dir/redis.password") timeout 3 redis-cli -h 127.0.0.1 -p "$redis_port" PING) == PONG ]]
}

wait_for() {
    local description=$1 deadline=$((SECONDS + 60))
    shift
    until "$@" >/dev/null 2>&1; do
        (( SECONDS < deadline )) || fail "$description did not become ready. Check $log_dir."
        sleep 1
    done
}

start_backends() {
    systemctl start "$pg_unit" "$redis_unit"
    wait_for PostgreSQL pg pg_isready -q -d postgres
    wait_for Redis redis_ready
}

provision_database() {
    local runtime_password migration_password
    runtime_password=$(<"$config_dir/database.password")
    migration_password=$(<"$config_dir/migration.password")
    # These installer-generated values are validated as hex by ensure_secret.
    pg psql -X -v ON_ERROR_STOP=1 -d postgres <<SQL
\set runtime_password '$runtime_password'
\set migration_password '$migration_password'
SELECT 'CREATE ROLE aws_panel LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aws_panel') \gexec
SELECT 'CREATE ROLE aws_panel_migrator LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aws_panel_migrator') \gexec
ALTER ROLE aws_panel PASSWORD :'runtime_password';
ALTER ROLE aws_panel_migrator PASSWORD :'migration_password';
SELECT 'CREATE DATABASE aws_panel OWNER aws_panel_migrator'
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'aws_panel') \gexec
\connect aws_panel
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT CONNECT ON DATABASE aws_panel TO aws_panel;
GRANT USAGE, CREATE ON SCHEMA public TO aws_panel_migrator;
GRANT USAGE ON SCHEMA public TO aws_panel;
ALTER DEFAULT PRIVILEGES FOR ROLE aws_panel_migrator IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO aws_panel;
ALTER DEFAULT PRIVILEGES FOR ROLE aws_panel_migrator IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO aws_panel;
SQL
}

panel() {
    local program=$1
    shift
    runuser -u "$panel_user" -- env -i PATH=/usr/bin:/bin "${backend[@]}" "$program" --config "$config" "$@"
}

migrate() {
    local program=$1
    env -i PATH=/usr/bin:/bin "${backend[@]}" AWS_PANEL_DB_USER=aws_panel_migrator \
        "AWS_PANEL_DB_PASSWORD_FILE=$config_dir/migration.password" "$program" --config "$config" migrate up
    panel "$program" migrate status
}

stage_release() {
    install -m 0755 "$work/aws-panel" "$binary.new"
    install -m 0755 "$work/aws-panel-deploy" "$manager.new"
}

activate_release() {
    mv -fT -- "$binary.new" "$binary"
    mv -fT -- "$manager.new" "$manager"
    if [[ ! -L $launcher ]]; then ln -s -- "$manager" "$launcher"; fi
}

install_panel() {
    local member_exists
    prepare_layout
    if [[ -f $unit_dir/$app_unit ]]; then systemctl stop "$app_unit"; fi
    prepare_postgres
    write_configuration
    write_units
    start_backends
    provision_database
    stage_release
    migrate "$binary.new"
    if [[ ! -f $keyring ]]; then panel "$binary.new" vault init; fi
    panel "$binary.new" vault status
    member_exists=$(pg psql -X -At -v ON_ERROR_STOP=1 -d aws_panel -c 'SELECT EXISTS (SELECT 1 FROM public.members)')
    if [[ $member_exists == f ]]; then
        ensure_secret "$config_dir/bootstrap.password" root 0600
        panel "$binary.new" admin init --username admin --password-stdin < "$config_dir/bootstrap.password"
    fi
    activate_release
    systemctl enable --now "$app_unit"
    wait_for 'AWS Panel' panel "$binary" healthcheck
    if [[ -f $config_dir/bootstrap.password ]]; then
        printf 'Initial administrator: admin\nInitial password: %s\n' "$(<"$config_dir/bootstrap.password")"
        rm -- "$config_dir/bootstrap.password"
    fi
    touch "$complete"
    printf 'AWS Panel %s installed. Open http://<server-ipv4>:%s\n' "$target" "$http_port"
}

save_backup() {
    local pending
    pending=$(mktemp -d "$data_dir/backups/.upgrade-XXXXXX") || return 1
    backup=$data_dir/backups/upgrade-$(date -u +%Y%m%dT%H%M%SZ)-${pending##*-}
    if cp -- "$keyring" "$pending/keyring.json" &&
        pg pg_dump -d aws_panel --format=custom > "$pending/database.dump" &&
        cmp -s -- "$keyring" "$pending/keyring.json" &&
        mv -T -- "$pending" "$backup"; then
        return 0
    fi
    rm -rf -- "$pending"
    return 1
}

upgrade_panel() {
    local current was_running=false
    current=$(program_tag "$binary") || fail 'Cannot read the installed version.'
    if [[ $current != "$target" && $(printf '%s\n' "$current" "$target" | sort -V | tail -n 1) != "$target" ]]; then
        fail "Downgrade from $current to $target requires restoring a matching backup."
    fi
    if systemctl is-active --quiet "$app_unit"; then
        if [[ $current == "$target" ]] && panel "$binary" healthcheck; then
            printf 'AWS Panel %s is already running.\n' "$target"
            return
        fi
        was_running=true
    fi
    locate_postgres
    start_backends
    stage_release
    systemctl stop "$app_unit"
    if ! save_backup; then
        if $was_running; then systemctl start "$app_unit"; fi
        fail 'Could not back up the paired database and keyring.'
    fi
    printf 'Pre-upgrade backup: %s\n' "$backup"
    migrate "$binary.new"
    panel "$binary.new" vault status
    activate_release
    systemctl start "$app_unit"
    wait_for 'AWS Panel' panel "$binary" healthcheck
    printf 'AWS Panel upgraded to %s.\n' "$target"
}

uninstall_panel() {
    local path unit
    if managed; then
        for path in "${directories[@]}"; do
            [[ ! -L $path ]] || fail "Refusing to remove symbolic link: $path"
            if awk -v path="$path" '$5 == path || index($5, path "/") == 1 { found = 1 } END { exit !found }' /proc/self/mountinfo; then
                fail "Unmount filesystems under $path before uninstalling."
            fi
        done
        if [[ -f $unit_dir/$app_unit ]]; then systemctl disable --now "$app_unit"; fi
        for unit in "$pg_unit" "$redis_unit"; do
            if [[ -f $unit_dir/$unit ]]; then systemctl stop "$unit"; fi
        done
        rm -f -- "${units[@]/#/$unit_dir/}"
        systemctl daemon-reload
        systemctl reset-failed "${units[@]}" 2>/dev/null || true
        if [[ -L $launcher && $(readlink -- "$launcher") == "$manager" ]]; then rm -- "$launcher"; fi
        if getent passwd "$panel_user" >/dev/null; then userdel "$panel_user"; fi
        if getent group "$panel_user" >/dev/null; then groupdel "$panel_user"; fi
        rm -rf --one-file-system -- "$prefix" "$data_dir" "$log_dir" "$config_dir"
        printf 'AWS Panel and its managed data were removed.\n'
    else
        new_install_paths
        printf 'AWS Panel has no managed installation.\n'
    fi
    rm -f -- "$lock_dir/lock"
    rmdir -- "$lock_dir"
}

case ${1:-} in
    install|upgrade)
        (( $# <= 2 )) || fail 'Expected at most one version tag.'
        [[ $# == 1 || $2 =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Version must match vX.Y.Z.'
        ;;
    uninstall)
        [[ $# == 2 && $2 == --yes ]] || fail 'Use uninstall --yes to delete the installation and its data.'
        ;;
    ''|-h|--help) usage; exit 0 ;;
    *) usage >&2; exit 1 ;;
esac

[[ $(uname -s) == Linux && -d /run/systemd/system && $EUID == 0 ]] || fail 'Run as root on a Linux system booted with systemd.'
install -d -m 0700 "$lock_dir"
exec 9>"$lock_dir/lock"
flock -n 9 || fail 'Another deployment command is running.'
[[ /proc/$$/fd/9 -ef $lock_dir/lock ]] || fail 'The deployment lock was removed. Retry the command.'
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [[ $1 == uninstall ]]; then
    uninstall_panel
    exit 0
fi
if [[ -e $launcher || -L $launcher ]]; then
    [[ -L $launcher && $(readlink -- "$launcher") == "$manager" ]] || fail "Existing launcher: $launcher"
fi
if [[ $1 == install ]]; then
    if managed; then
        [[ ! -f $complete ]] || fail 'AWS Panel is installed. Run aws-panel-deploy upgrade.'
    else
        new_install_paths
    fi
    command -v apt-get >/dev/null || fail 'The installer requires Debian or Ubuntu with apt.'
    install_dependencies
elif ! managed || [[ ! -f $complete ]]; then
    fail 'No completed installation found. Run install first.'
fi

work=$(mktemp -d)
requested=${2:-}
if [[ $1 == install && -x $binary ]]; then
    current=$(program_tag "$binary") || fail 'Cannot read the version of the interrupted installation.'
    [[ -z $requested || $requested == "$current" ]] || fail "Finish the interrupted install of $current first."
    requested=$current
fi
download_release "$requested"
if [[ $1 == install ]]; then install_panel; else upgrade_panel; fi
