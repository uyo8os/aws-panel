# AWS Panel

面向小团队的自托管 AWS 多账号管理面板。团队成员用各自的面板账号登录，在授权范围内查看和管理多个 AWS 账号的实例、地址、区域与配额；所有云端修改都先生成预览，再作为可追踪、可恢复的任务执行。

## 功能

- **概览**：账号池的实例、公网 IPv4、已启用区域，以及 EC2 / Lightsail vCPU 与 Bedrock 模型配额汇总；集中列出需要处理的连接、采集和配额问题。
- **实例**：EC2、Lightsail 与 Wavelength 实例的统一列表和详情面板，支持手动与定时同步；按 UTC 月统计每个实例的进出流量，Lightsail 额度池用量接近上限时提醒。
- **创建与管理**：批量创建 Lightsail、创建 EC2，两类实例均支持启动、停止、重启和终止。提供 SSH 密钥或 root 密码登录、双栈网络准备、固定 IP 自动绑定与一键更换。
- **Wavelength**：Zone Group 开通、双子网网络准备、业务实例与父区域入口，入站 EIP 与出站 Carrier IP 分别管理。
- **区域与配额**：批量启用 AWS 区域；按账号、区域查询适用配额与用量。
- **任务中心**：逐目标、逐步骤的执行结果，实时进度、取消与选择性恢复。
- **账号与代理**：静态密钥、临时凭据和 AssumeRole 连接；账号默认 SOCKS5 / HTTP 代理，连接可单独覆盖，代理故障不回退直连。
- **团队与安全**：管理员 / 操作员 / 只读成员三种角色与按账号授权；凭据 AES-256-GCM 加密存储，主密钥外置并支持轮换；完整审计记录。

## 技术栈

| 部分 | 选择 |
| --- | --- |
| 应用 | Go 单进程：Hertz HTTP、Asynq Worker、调度器与 outbox 发布器 |
| 页面 | Go html/template、htmx、Tabler，静态资源嵌入二进制，无需 Node.js |
| 数据 | PostgreSQL（GORM、golang-migrate）；Redis 用于队列、缓存和限流 |
| AWS | AWS SDK for Go v2，每个连接独立的 HTTP 客户端与出口 |
| 部署 | Linux 二进制、systemd、独立 PostgreSQL 和 Redis |

界面、日志、数据库会话和调度统一使用北京时间（Asia/Shanghai）。

## 快速开始

在带 systemd 的 Debian 或 Ubuntu 上安装，支持 x86_64 和 ARM64。安装器从 [GitHub Releases](https://github.com/uyo8os/aws-panel/releases) 下载最新稳定版并校验二进制，然后初始化数据库、密钥和管理员账号。

```sh
(
  set -e
  installer=$(mktemp)
  trap 'rm -f -- "$installer"' EXIT
  curl -fsSL https://github.com/uyo8os/aws-panel/releases/latest/download/aws-panel-deploy.sh -o "$installer"
  sudo bash "$installer" install
)
```

在服务器安全组和防火墙放行入站 TCP `2087` 后，打开 `http://<服务器公网IPv4>:2087`，使用 `admin` 和安装时输出的随机密码登录。

也可以在同机的坤面板或 Nginx 中把站点转发到 `http://127.0.0.1:2087`。默认配置支持公网 IPv4 的 HTTP 和域名的 HTTPS。HTTPS 证书配置在代理站点上。[反向代理配置与旧版本升级](docs/deployment.md#https-与反向代理)

1. 在“账号与代理”中按需添加代理，然后点击“添加账号”，填写名称和 Access Key 即可接入；账号 ID 自动推算，保存后立即验证身份。
2. 在“成员”中添加团队成员，并在账号的“访问权限”中授予 read 或 operate。
3. 在“概览”中刷新账号池，或在“实例”中同步资源。

应用配置文件位于 `/etc/aws-panel/aws-panel.yaml`，修改后运行 `sudo systemctl restart aws-panel`。[部署与配置](docs/deployment.md)

## 常用管理命令

| 操作 | 命令 |
| --- | --- |
| 查看状态 | `sudo systemctl status aws-panel` |
| 启动 / 停止 / 重启 | `sudo systemctl start aws-panel` / `sudo systemctl stop aws-panel` / `sudo systemctl restart aws-panel` |
| 跟踪应用日志 | `sudo tail -f /var/log/aws-panel/app.log` |
| 查看已安装版本 | `/opt/aws-panel/aws-panel version` |

更多命令包括开机启动、检查依赖服务和验证面板就绪状态。[完整管理命令](docs/deployment.md#常用管理命令)

## 升级与卸载

`upgrade` 会备份数据库和主密钥，再应用目标版本的迁移。传入版本标签可选择指定的稳定版。

```sh
sudo aws-panel-deploy upgrade
```

完整卸载会永久删除面板的服务、二进制、配置、日志、数据库、Redis 数据、密钥和本机升级备份。如需保留数据，先把配对备份移到安装目录之外。

```sh
sudo aws-panel-deploy uninstall --yes
```

## 发布版本

版本号从 [VERSION](internal/app/buildinfo/VERSION) 嵌入程序。发布新版本时，把该文件改成 `X.Y.Z`，同步更新 [Publish release](.github/workflows/publish-release.yml) 中输入框的默认值 `vX.Y.Z`，再把改动合入默认分支。

- **标签触发**。在包含目标版本的提交上创建并推送标签，例如 `git tag v0.1.4` 和 `git push origin refs/tags/v0.1.4`。
- **手动触发**。在仓库的 **Actions → Publish release → Run workflow** 中选择分支并填写 **Stable version tag (vX.Y.Z)**。标签缺失时，工作流在测试和构建通过后创建指向所选提交的标签。标签指向不同提交，或已有同名 Release 或草稿时，工作流会报错停止。

发布工作流在 x86_64 构建作业内运行 Go 单元测试。两个架构都运行构建出的程序来核对版本，全部通过后上传归档、安装脚本和 `SHA256SUMS`，并设为 **Latest**。上传中断若留下草稿，处理该草稿后再重试。

分支推送和 Pull Request 会运行静态检查与 Go 单元测试。需要完整集成、竞态检测和 HTTP 端到端测试时，在 **Actions → Checks → Run workflow** 中选择目标分支。该作业用临时 PostgreSQL 和 Redis 实例验证面板二进制。

仓库需要启用 GitHub Actions，且默认分支已包含工作流才能显示 **Run workflow**。发布使用 GitHub 自动提供的 `GITHUB_TOKEN`，发布任务声明了 `contents: write`，无需添加仓库 Secrets。带标签规则的仓库需允许创建目标标签。如果已有要求使用签名标签的规则，先按规则推送签名标签即可沿用该标签。

## 文档

| 文档 | 内容 |
| --- | --- |
| [部署与配置](docs/deployment.md) | 安装、配置项、环境变量、HTTPS 反向代理、云端写入开关、升级 |
| [备份、恢复与运维](docs/operations.md) | 配对备份、空卷恢复、主密钥轮换、故障定位 |
| [账号、代理与成员权限](docs/accounts.md) | 账号接入、认证方式、代理出口、角色与账号授权 |
| [IAM 权限](docs/iam.md) | 各功能所需的 AWS 动作与策略示例 |
| [概览](docs/dashboard.md) | 账号池统计口径、刷新与配额汇总 |
| [实例](docs/instances.md) | 资源同步、Lightsail 与 EC2 创建管理、网络、固定 IP、配额、目录缓存 |
| [Wavelength](docs/wavelength.md) | Zone 开通、网络准备、双实例入口与 Carrier IP |
| [区域启用](docs/regions.md) | 批量启用区域与状态核对 |
| [任务中心](docs/tasks.md) | 任务状态、取消、恢复与可靠性保证 |
| [架构](docs/architecture.md) | 模块划分、任务执行模型、凭据与出口、数据与时区约定 |
| [开发](docs/development.md) | 本地构建、测试、接口生成、扩展执行器 |
| [界面设计规范](DESIGN.md) | 视觉 token、布局与组件规则 |

JSON API 的 Swagger 文档位于 [api/generated/swagger.json](api/generated/swagger.json)。

## License

Copyright (c) 2026 Ember Moth

本项目采用 [MIT License](LICENSE-MIT) 或 [Apache License 2.0](LICENSE-APACHE) 双许可证，使用者可任选其一。

SPDX-License-Identifier: `MIT OR Apache-2.0`

第三方依赖和随附资源保留各自的许可证与版权声明；前端资源的许可证位于 [web/static/vendor](web/static/vendor)。
