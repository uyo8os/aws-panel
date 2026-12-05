# 备份、恢复与运维

数据库与主密钥必须配对备份、配对恢复，数据库中的凭据密文只能由对应的主密钥解密。

## 二进制安装运维

`aws-panel-deploy upgrade` 会在停止应用后写出 `database.dump` 和 `keyring.json`，存入 `/var/lib/aws-panel/backups` 的同一个私有目录。按[二进制部署说明](deployment.md#升级与完整卸载)管理升级和卸载。需要保留的备份应另外保存，且数据库归档与密钥都应使用私有存储。

使用本机安装的二进制管理主密钥时，以 `aws-panel` 用户运行并加载安装器生成的运行参数。以下命令可在 Bash 中查看密钥状态，把 `status` 改为 `rotate` 可轮换密钥。

```bash
mapfile -t backend < /etc/aws-panel/backend.env
sudo -u aws-panel env "${backend[@]}" /opt/aws-panel/aws-panel \
  --config /etc/aws-panel/aws-panel.yaml vault status
```

应用日志在 `/var/log/aws-panel/app.log`。数据库和 Redis 的日志分别为同目录下的 `postgres.log` 和 `redis.log`。

## 离线备份

一键安装的实例可在升级之外手动备份。暂停主密钥轮换和其他数据库写入，保持 PostgreSQL 和 Redis 运行。以下命令会在应用停止期间导出数据库和主密钥，命令结束时恢复应用。

```sh
sudo bash <<'SH'
set -eu
umask 077
backup=$(mktemp -d /var/lib/aws-panel/backups/manual-XXXXXX)
systemctl stop aws-panel
trap 'systemctl start aws-panel' EXIT
runuser -u postgres -- pg_dump --host /var/lib/aws-panel/postgres --port 55432 \
  --username postgres --dbname aws_panel --format=custom > "$backup/database.dump"
install -m 0600 /var/lib/aws-panel/keys/keyring.json "$backup/keyring.json"
/opt/aws-panel/aws-panel version > "$backup/version.txt"
printf 'Backup complete: %s\n' "$backup"
SH
```

数据库归档保留对象所有者和 ACL。收到完成提示后，把同一目录中的两个文件分别存入私有备份位置，并保留配对关系。主密钥目录使用 0700，文件使用 0600。数据库归档包含成员密码哈希、会话哈希和加密凭据，也应使用私有存储。

Redis 不保存任务的权威状态，不需要备份。恢复后使用空 Redis，由 PostgreSQL 中的任务与 outbox 重建待投递消息；登录限流计数不保留。

## 恢复到新实例

使用与备份 schema 匹配的二进制，准备空的 PostgreSQL 数据库和 Redis 实例，创建对应的迁移角色和运行角色。保持应用停止，并在配置中关闭云端写入。

用 `pg_restore --exit-on-error --single-transaction` 将归档导入空库，保留对象所有者和 ACL。将配对的 `keyring.json` 安装到配置指定的路径，所有者设为应用运行账号，权限设为 0600。完成后运行 `migrate status` 和 `vault status`，核对运行角色权限并撤销从备份恢复的旧会话，再启动应用。

1. 管理员用备份时有效的密码登录。若备份早于成员禁用、角色或密码变更，先核对这些访问控制记录，再开放团队访问。
2. 检查账号、连接、代理、任务与审计，重新验证连接。
3. 核对 AWS 上的实际资源。恢复数据库不能回滚 AWS，备份之后创建或修改的资源可能不在归档中。不要让旧实例和恢复实例同时执行云端任务。
4. 确认无误后再开启云端写入。

恢复中断或验证失败时应用保持停止。不要向已有部分数据的项目反复导入；保留备份，在新的空项目中重试。

## 主密钥轮换

主密钥由 `secrets.keyring_file` 指定，一键安装时位于 `/var/lib/aws-panel/keys/keyring.json`。数据库保存带密钥 ID、随机 nonce 和所有者绑定的 AES-256-GCM 密文，覆盖 AWS 密钥、Session Token、External ID、代理认证以及实例 root 密码哈希。

```sh
./bin/aws-panel vault status
./bin/aws-panel vault rotate
./bin/aws-panel vault status
# rotate 中断后，保留同一密钥文件，继续迁移密文
./bin/aws-panel vault reencrypt
# 确认数据库和需要恢复的旧备份都不再依赖旧密钥后
./bin/aws-panel vault retire --key-id old-key-id
```

- `init` 只创建新文件，从不覆盖已有密钥。不要用重新初始化代替恢复旧密钥。
- 轮换与凭据修改串行执行：先原子写入同时包含新旧密钥的文件，再在事务中重加密。失败时数据库回滚、文件保留新旧密钥，可用 `reencrypt` 继续。
- `retire` 拒绝移除当前密钥或仍被数据库引用的密钥，但不会检查离线备份；旧备份可能仍需要旧密钥。
- 轮换后立即备份密钥文件，并重新验证相关连接。
- 工具只输出密钥 ID 和引用数量，不输出密钥内容。

## 故障定位

| 现象 | 处理 |
| --- | --- |
| 应用未就绪 | 查看 `systemctl status aws-panel` 与应用日志，运行 `migrate status`，检查数据库与 Redis 连接 |
| 密钥不可用或解密失败 | 检查密钥文件路径、0600 权限及与数据库的备份对应关系 |
| AWS 身份或代理失败 | 查看连接验证结果中的分层错误（配置、代理、网络、TLS、AWS、账号匹配）；代理故障不会回退直连 |
| 任务不推进 | 查看任务步骤的错误、下次检查时间、发起成员当前权限和连接版本；数据库是任务状态的权威记录 |
| Redis 数据丢失 | 修复 Redis 并保持原 PostgreSQL；维护循环会补投未完成步骤，已发出的云端请求先核对 |
| AWS 返回结果不确定 | 任务保持“需要处理”；按任务中的资源引用、标签和 AWS 记录核对，不要直接再次创建 |
| 取消后仍有资源 | 取消不撤销已被 AWS 接受的请求，按任务中的资源引用人工处理 |

日志和审计只记录脱敏的错误分类与请求 ID，凭据不会进入日志。管理员可在“审计”页按动作、成员和时间查询；任务详情保留每次尝试使用的连接与代理版本。
