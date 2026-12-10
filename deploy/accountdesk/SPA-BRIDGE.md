# 已上线主站的首次接入

## 长流验收

先用 `python3 -B deploy/accountdesk/witness.py selftest` 校验探针。真实容器演练需独立测试 Docker daemon：按发布手册准备正常和故障镜像，在专用测试网络上预置一个别名为 `sub2api` 的**虚构核心**，将 `witness.py` 放进 Python 容器，运行 `python /fixture/witness.py serve` 并将 8080 仅映射至宿主环回端口。此 fixture 只提供 `/health` 和递增序号的本地 SSE，没有业务、数据库或账号。不要在实际核心新增这种端点，也不要用收费推理请求代替。

在已初始化、从未发布的 `accountdesk-rehearsal-*` 状态目录运行：

```sh
python3 -B deploy/accountdesk/witness.py verify \
  --state /var/lib/accountdesk-rehearsal-01 --core-health-port 18080 \
  --first smoke-A accountdesk-ci:smoke-A \
  --second smoke-B accountdesk-ci:smoke-B \
  --bad-ready smoke-bad accountdesk-ci:smoke-bad
```

它在**同一个 TCP 连接**上读取并核对 fixture 身份、随机流 ID 和每个 seq，运行真实发布/故障/回滚；对变更前后的容器 ID、PID、StartedAt、RestartCount 任一变化报错。不得将仅有 selftest 或 mock 发布测试的结果标成真实 Docker 切换成功。

## 接线

日常发布使用独立账号台代理。下面是已有 Vue SPA 的**一次性**接入步骤，不属于每次发布脚本，不能将它复制进核心 Compose 或推理路由。未实施首次接入的站点继续使用原来的账号台。

1. 先在单独构建机生成镜像，启动独立部署并通过内部探针。在独立桌面的两个文档地址与两个 API 可用前，保持主站原配置。保留旧核心镜像、数据卷、网卡与 WebSocket/SSE worker。
2. 在宿主的**测试站 HTTPS vhost** 引入 `deskctl.py init` 生成的 `main-site.include`（含私有 ingress 凭据，不应公开）。它只接管 `/admin/account-desk`、`/admin/account-desk/settings`、`/_account-desk/` 版本资源、`/api/v1/admin/account-desk/intake` 和 `/api/v1/admin/account-desk/step-up`。不要把整个 `/admin/` 或 `/api/` 转给账号台。OAuth、正式推送和号池仍需主站在线。
3. 已有主站侧栏用 `router-link` 在浏览器内切页，单纯增加 Nginx 精确路由只会改变**直接访问或刷新**。后续主站 UI 可以把账号台入口作为普通同源 `<a href="/admin/account-desk">`。对当前已经部署的旧版，可以用下面的兼容桥，核心二进制无需重启。

## 旧 SPA 的可选兼容桥

仅对**主站 HTML 文档**引入 `<script defer src="/_account-desk/bridge.js"></script>`。桥运行时只监听去两个账号台地址的同源点击和浏览器返回，不拦截 API，不处理任何令牌。在适用的 HTML location 里可用：

```nginx
# 在已有的 UI 文档代理 location 内；保留该 location 的 Host、真实 IP、
# UA、超时、CSP 与既有安全头。不要把 sub_filter 设在全站或网关上。
proxy_set_header Accept-Encoding "";
sub_filter_once on;
sub_filter '</head>' '<script defer src="/_account-desk/bridge.js"></script></head>';
```

示例只适用于已启用 `ngx_http_sub_module` 且 CSP 允许同源外部脚本的站点。不要为此放宽策略。如果原来只有 `location /`，应针对已有的管理页面、登录页、仪表盘等 **HTML 文档单独设 location**，复制相同的核心 upstream/代理头；绝不在 `/v1/`、`/api/`、`/responses` 或 WebSocket 路由插入内容过滤器。入口 HTML 来自多个路径时逐一核对。不能满足这一条件时先采用直接访问，或在下一次主站计划内发布时改为普通链接。已打开的旧浏览器标签页在首次接线后需刷新一次。

## 首次接入门槛

- 新旧配置都做 `nginx -t`，私下保存原 vhost、include 和权限。首次引入精确 location 需要共享 Nginx **一次 graceful reload**；核查 `worker_shutdown_timeout`，若无法保障现存长流，延后首次接线。后续账号台发布、回滚都仅 reload 专属 edge。
- 核对原主站的 IP/UA 绑定：宿主覆盖客户端地址，独立代理保留 UA，核心最终观察到的客户端地址必须和直接登录一致。首先用可丢弃的测试管理员会话验证；不要尝试伪造地址、放宽核心可信代理或使用业务管理员的活动会话试错。
- 控制台 GET、关闭弹窗和预览必须零写入。用合成资料手动确认后应只发一次录入请求，无附加验证码。主站仍须确认当前会话拥有管理员权限；导入行的 2FA 只作被加密的账号资料。
- 初次挂接前后，对原核心容器至少比对 `Id / State.StartedAt / RestartCount / State.Pid`，并在隔离环境先演练一条跨切换的持续 HTTP/SSE 请求，核对连续事件与正常结束。一次 `/health` 返回 200 不能证明已存在的连接从未中断。
- 初次接线失败，撤回本次增设的精确 locations 和 HTML 桥，恢复旧 vhost、验证后 graceful reload；不要恢复核心数据库，不要执行主站 `compose down/up`。过渡期客户端重新加载原账号台即可。

## 日常更新边界

独立的页面、文本解析器、建档和资料表变更属于账号台；正式推送的契约或核心调度算法变更属于主站发布。账号台只通过现有 API 请求核心，永远不写核心账号表。核心 401/403、不可达或当前操作要求的主站验证未通过时，账号台终止相应操作；不会自行重试、推送或恢复调度。

构建机应独立于号池。若运行在同一主机，CPU、内存、PID 限制仍不能隔离整机故障；为数据库、Docker 镜像和历史静态资源设置独立磁盘或配额及告警。要对物理资源耗尽也隔离，使用专门的管理节点，复用同域入口，不把依赖反向加到推理数据路径上。
