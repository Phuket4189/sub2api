# Account Desk 独立发布

当前功能与后续规划见 [IMPLEMENTATION.md](IMPLEMENTATION.md)。独立协议执行器的源码、配置和接口差异见 [platform-protocol/README.md](platform-protocol/README.md)。

发布单元为同一个不可变镜像中的 `accountdesk` 二进制、专库 SQL 和版本化前端。发布脚本只连本地 Unix Docker socket，固定 Compose project `accountdesk-release`；主站与共享 Nginx 均不在 Compose 内。常规发布没有主站 reload、核心命令、远程执行、源码构建、镜像 pull、卷删除或全局清理步骤。

## 上线前条件

- Linux Docker Engine、本地 Unix socket、Compose v2.24+、Python 3.9+；命令从仓库根运行。状态目录在源代码目录以外，由单一运维账户持有，权限 0700；该账户有本地 Docker 操作权限。`ACCOUNTDESK_DOCKER_SOCKET` 可指定 rootless 的绝对 socket 路径。不要在同一 daemon 运行两份实例，共享 project 名是有意的保护。
- 现有**专用私网**上已有唯一被批准的 `sub2api:8080` API 端点（核心进程或只开放所需端点的小型门面），Docker DNS alias 必须为 `sub2api`。初始化填实际网络名、端点容器名；控制器核对私有子网和在线成员，只允许此端点与有本实例标签的两个槽，并保存首次看到的端点容器 ID。存在 PostgreSQL/Redis/其他容器即停止。普通生产项目默认整网不合格；不能缺网时让脚本去接管、连接或重建核心。`front`、`data` 均为本项目新建，专库只连 `data`，无宿主映射。门面应只允许 `GET /health`、`GET /api/v1/auth/me`、`GET /api/v1/admin/account-desk`、（新版批量录入仅使用上述 GET；与旧版并存期间可保留旧版使用的 `POST /api/v1/user/totp/step-up`），保留鉴权与可信来源语义。
- 预留一段无冲突的私有 IPv4（默认 `172.30.244.0/28`，edge 固定 `.2`）和一个空闲的宿主 loopback 端口（默认 18091）。仅 edge 发布端口；NGINX 模板适用于**宿主 Nginx 或 host-network Nginx**。普通 bridge 容器里的 127.0.0.1 指该容器自身，不能直接使用模板或改绑公网补救。
- 在首次接入前核对现有核心对 slot/门面 TCP 来源的信任、主站 trusted real-IP 链和 CDN/WAF 真实地址规范化。主站覆盖写入该客户端地址、原始 User-Agent 和专用随机 ingress 头；edge 验证 ingress 头、剥离它、传递 IP/UA，后端只信任这个 edge 的 `/32`。请勿通过放宽整个 Docker 网段、更换全局 auth 配置或重建核心来绕过验证；不匹配就停在预发。外层 WAF、APM、反代审计、调试日志、交换空间策略均要按敏感录入/MFA处理，排除明文请求体、Authorization 和 Cookie。宿主 include 和 edge 明确 HTTP/1.1 流式转发，关闭请求缓冲，正文上限 1 MiB；edge 临时目录为 tmpfs。
- 独立卷数据库、Docker 镜像存储及状态盘需隔离容量/配额并监控宿主可用空间、inode 和日志。控制器新发布前要求状态盘至少 1 GiB 空余，再加候选镜像字节数作为静态解包预算；这不是 Docker data-root/数据库物理磁盘配额。旧静态包和槽镜像常保留，容量预算要随发布数增长。Compose 限制各服务 CPU/内存/PID，容器全部 drop ALL、只读根文件系统和 no-new-privileges（PG 使用专用可写卷）。

## 1. 在独立 CI 构建镜像

优先使用独立构建机；不要在生产主机执行编译、依赖安装或构建缓存清理。CI 使用专用 buildx builder，一次性设置上限后执行：

```sh
docker buildx create --name accountdesk-ci --driver docker-container \
  --driver-opt memory=3g,memory-swap=3g,cpu-period=100000,cpu-quota=100000 \
  --buildkitd-config deploy/accountdesk/buildkitd.toml
sh deploy/accountdesk/build.sh desk-20261206-01 linux/amd64
```

ARM64 节点选择 `linux/arm64`。前端构建工作目录 `/src/frontend`，命令 `ACCOUNT_DESK_RELEASE=<id> pnpm exec vite build --config vite.accountdesk.ts`；`dist-account-desk/<id>/desk.html` 和 `assets` 被装入镜像 `/app/ui/`。Go 工作目录 `/src/backend`，目标 `./cmd/accountdesk`，无需内嵌核心 SPA。镜像 `org.sub2api.accountdesk.release` 标签必须等于参数 ID。

通过既有签名/摘要核验与镜像配送流程，将候选和基础镜像预先送至目标本机，例如 CI 的 `docker image save ...` + 本机核验制品后 `docker image load --input ...`。推荐由运营指定审核过的 `postgres:16-alpine@sha256:...`、`nginx:stable-alpine@sha256:...`；PG 必须是 16 Alpine 的 UID 70、`/var/lib/postgresql/data` 卷约定，edge 需带 nginx、mime types，支持以 UID 101 启动。部署不会自动拉取镜像。

## 2. 初始化，先发布，最后一次性接入主站

```sh
S=/var/lib/accountdesk-release
python3 -B deploy/accountdesk/deskctl.py --state "$S" init \
  --core-network accountdesk-core-api --core-endpoint sub2api --port 18091
python3 -B deploy/accountdesk/deskctl.py --state "$S" publish desk-20261206-01 accountdesk-ci:desk-20261206-01
python3 -B deploy/accountdesk/deskctl.py --state "$S" status
```

`init` 仅写全新本地目录，拒绝覆盖。可用 `--subnet`、`--pg-image`、`--edge-image` 指定现场预审值。随机生成各自独立的 PG bootstrap 密码、应用密码、64 个 hex 字符的加密密钥（32 字节）及 ingress 凭据。应用只能使用 `postgres://accountdesk:…@accountdesk-db:5432/accountdesk?sslmode=disable`；主库/外部 DSN 在任何 Docker 命令前即被拦截。文件凭据保存在 0700 保护目录；Compose 对非 root 容器只挂载各自所需的单个文件。不要重跑 init 试图重建密钥。把状态、私钥、专库加密备份作为同一恢复集合并分权保管，分别演练数据库/密钥恢复；持有单独 DB 备份不能解密原始建档材料。

首次发布前，根 agent/运维在变更窗口备份**现有 vhost 与原 include**，记录哈希和旧路由行为，并核对共享 Nginx `worker_shutdown_timeout` 与在途长流、WAF、缓存和连接排空策略。发布通过后，将 `$S/main-site.include` 作为受控 **server 级** include 挂载至已审核 vhost（内容含 ingress 凭据，保持 0600/root 可读，勿粘贴、记录或用 `nginx -T` 打印）。该文件恰有五个 location：

| 匹配 | 归属 |
|---|---|
| `= /admin/account-desk`、`= /admin/account-desk/settings` | 当前 desk.html；no-store，同源 CSP，无外部脚本 |
| `^~ /_account-desk/` | `bridge.js` 为稳定无缓存入口；按 release 寻址的 assets 长缓存 |
| `= /api/v1/admin/account-desk/intake`、`= /api/v1/admin/account-desk/step-up` | 当前 desk 后端 |

其余 URL（含列表、OAuth、check、refresh、publish、主站 `/assets/`、`/v1/`）保持原主站路由；没有 `/admin/`、`/api/v1/admin/account-desk/` 或站点根通配接管。两页面可直接整页访问；已有主站 SPA 内部点击还需主站一次性加载稳定桥。桥由上层维护，文件位于本目录，edge 仅在 `/_account-desk/bridge.js` 读取，参见同目录 SPA-BRIDGE.md。手工仅在首次窗口执行主站语法检查 `nginx -t` 和经批准的共享 Nginx 优雅重载；平时发版/回滚从不执行此操作。

`/readyz`、`/health` 和匿名 401 通过不代表管理员会话链已验证。先在预发/限流量入口用**独立的一次性管理员会话**验证原 IP/UA、实际录入、匿名写入拒绝和主站其余请求。切勿用在线业务管理员会话首试，强绑定不一致时核心可能撤销整个会话族。首次 `previous=null` 没有应用层上一版：若首次接入失败，运维还原变更前的 vhost/include 和旧桥接配置，执行 `nginx -t` 后在该窗口优雅重载并验证原路由、老连接。不要重启共享代理或核心容器。

## 3. 日常蓝绿、回滚与故障处置

```sh
S=/var/lib/accountdesk-release
python3 -B deploy/accountdesk/deskctl.py --state "$S" publish desk-20261206-02 accountdesk-ci:desk-20261206-02
python3 -B deploy/accountdesk/deskctl.py --state "$S" rollback
python3 -B deploy/accountdesk/deskctl.py --state "$S" recover
python3 -B deploy/accountdesk/deskctl.py --state "$S" status
```

- 单操作系统文件锁互斥。服务、卷校验 project 与本实例标记；`up` 指名服务并使用 `--no-deps --no-build --pull never`。DB 和 edge 加 `--no-recreate`。初始化 PG 后用应用角色 TCP 执行 `SELECT 1` 才算健康；迁移容器只接专库网络并执行 `accountdesk migrate /app/desk-schema.sql`；槽执行 `accountdesk serve`。
- 注册 release 后 ID 一次性消费，失败也保留以阻止复用。记录不可变镜像 ID、专用本机 tag、SQL SHA-256。已有活动版本时 SQL 哈希需相同；跨版本迁移须单独审核兼容性/备份，常规热发布不会做破坏性 DDL，也不会随回滚恢复数据库。
- 先启动闲槽，校验真实容器镜像 ID、其自身 `/readyz`、到既有核心 `/health` 及两条匿名 API 返回 401，再校验 HTML 中的版本前缀和脚本样式，通过 edge 核对入口资产及桥的字节。成功才原子替换 edge 路由并执行专属 edge 的 `nginx -t` / `nginx -s reload`；用新连接验证两页面内容、release 标记、经 edge 的候选就绪和两条 401，再提交持久 ledger。网页缓存为 private/no-store；immutable 版本目录长留，旧标签仍可加载旧 JS/CSS。批量录入在预览确认后凭有效的交互式管理员会话提交，无独立验证码；主站 OAuth、推送及登录验证按各自原策略执行。旧标签页请先刷新。
- 候选就绪、依赖、静态资源任一失败，旧路由原样保留。edge 切流后校验失败自动恢复已提交路由；若连恢复也出错，保留 `switch.pending`，修复 edge 进程/磁盘故障后立即执行 `recover`。SIGKILL/断电可能落在 reload 与提交之间，**恢复命令按已提交 ledger 重新加载并验证**；在主机服务启动/运维监控中安排 `recover`，勿仅凭 `status` 认定在服版本。`status` 展示的是 committed 状态与 pending 标记，而非实时探测。
- 复用闲槽前检查专属 edge 的旧 worker；若仍在排空长请求，会在短暂等待后退出，不覆盖该槽或消费候选 ID。上一槽被失败候选占用时，`rollback` 会从留存的精确镜像重建该槽并再走 readiness 和资产校验。没有可用上一版、镜像遗失、核心网成员变化或数据库不可用时返回失败，禁止回退到主库、临时放行或清理卷。端点发生计划更换时，须由运维复核新容器、代理信任、流量连续性，再变更受保护的 `core-endpoint.id`，不要盲删身份记录。没有自动垃圾回收；另行审核静态保留期、镜像/备份与卷范围，勿做全局 prune。

## 4. 重现故障与验证

无需 Docker 的离线回归命令：

```sh
(cd deploy/accountdesk && python3 -B -m unittest -v test_release)
```

真实演练只在**与生产分离的 Docker daemon**、空白命名卷、专用 proxy 网络及只读测试核心 HTTP `/health` 下进行。示例由独立构建节点准备第二个正常 release 和带相同 SQL 的故障镜像，后者只在 serve 时不会监听，迁移仍正常：

```sh
sh deploy/accountdesk/build.sh smoke-A linux/amd64
sh deploy/accountdesk/build.sh smoke-B linux/amd64
docker build --build-arg BASE=accountdesk-ci:smoke-A --build-arg ACCOUNT_DESK_RELEASE=smoke-bad \
  -f deploy/accountdesk/Dockerfile.fault -t accountdesk-ci:smoke-bad deploy/accountdesk
```

把三个制品预载进演练 daemon，以下 `18080` 是已存在的**本机测试核心** HTTP 端口，不能填实际公网地址。测试不创建或操纵核心容器。

```sh
S=/var/lib/accountdesk-rehearsal-01
python3 -B deploy/accountdesk/deskctl.py --state "$S" init --core-network desk-fixture-api --core-endpoint fixture-api --port 18091
python3 -B deploy/accountdesk/rehearse.py --state "$S" \
  --first smoke-A accountdesk-ci:smoke-A --second smoke-B accountdesk-ci:smoke-B \
  --bad-ready smoke-bad accountdesk-ci:smoke-bad --core-health-port 18080
```

验收证据为采样数量、双版本、失败候选 release、回滚回原版本与核心端点 ID 不变；同时每轮采样真实核心 `/health`、desk 页面当前 HTML 和旧标签页入口资源。采样是窗口内证据，无法证明两个采样点间的所有请求。端点 ID 相同也无法识别同容器被重启，完整上线凭证另由根 agent/已有监控对比核心 PID、StartedAt、RestartCount、请求/长流连续性；不向此发布器添加核心容器命令。该演练保留现场供核查，不删除任何数据库、镜像或卷。
