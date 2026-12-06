# REST API

`/api/v1` 是给脚本、CI 和自动化平台用的管理接口：JSON 请求体、标准 HTTP 方法、明确的错误码。后台页面能做的事（客户端、隧道、域名）都能通过它完成。

老的表单式接口（`/index/add`、`/client/list`，见 [web api](api.md)）仍然可用，但它需要自己算 `auth_key` 与时间戳，且参数是表单。新接入建议直接用本文的 REST 接口。

> 客户端（`npc`）也有同风格的本地 API：查连接状态、增删服务端、改 `vkey` / `conn_type` 并热重连，见 [客户端 REST API](npcapi.md)。

## 开启与配置

API 默认**关闭**，在 `nps.conf` 里配置 `api_key` 后生效，改完重启 nps。

> 需要 **0.26.13 及以上**的服务端二进制。旧版本没有这些路由：所有 `/api/v1/*`（含
> `/health`）都返回 `404`；`404` 表示二进制太旧，`503 api_disabled` 才表示没配 `api_key`。
> 后台「帮助与支持 → 鉴权与 API」页面保存 `api_key` 后立即生效，写盘与内存同步，无需重启。

```ini
#启用 API，值就是调用方要带的密钥，建议 32 位以上随机串
api_key=7f3c1a9e5b2d48c6a0e9f4b7d1c2e8a5
#只允许这些来源调用，格式同 allow_ip（单 IP / CIDR / 前缀通配）
api_allow_ip=203.0.113.10,10.0.0.0/8
#每个来源 IP 每分钟的请求上限，0 表示不限制
api_rate_limit=300
#只读模式：拒绝所有写操作，只允许查询
api_read_only=false
```

`api_key` 为空时所有 `/api/v1` 请求返回 `503 api_disabled`，探活接口 `/api/v1/health` 除外。

## 认证

三种方式任选其一：

```bash
#1. Bearer（推荐）
curl -H "Authorization: Bearer <api_key>" http://127.0.0.1:8080/api/v1/tunnels

#2. 自定义头
curl -H "X-Api-Key: <api_key>" http://127.0.0.1:8080/api/v1/tunnels

#3. 后台 web 账号（Basic，便于调试，等价于登录后台的权限）
curl -u admin:123 http://127.0.0.1:8080/api/v1/tunnels
```

认证失败返回 `401` 并带 `WWW-Authenticate`，来源不在 `api_allow_ip` 里返回 `403`。

## 通用约定

- 请求体必须是 JSON，字段名拼错会直接 `400`（不会静默忽略）。
- 请求体上限 1MB。
- 响应固定带 `X-Request-Id`，同一个 id 也出现在响应体的 `request_id` 里，便于对日志。

成功：

```json
{"ok": true, "data": { ... }, "request_id": "a1b2c3d4"}
```

失败：

```json
{"ok": false, "error": {"code": "invalid_argument", "message": "port must be between 1 and 65535"}, "request_id": "a1b2c3d4"}
```

| HTTP | code | 含义 |
| --- | --- | --- |
| 400 | `invalid_argument` | 参数校验失败 |
| 401 | `unauthorized` | 缺少或错误的凭据 |
| 403 | `forbidden` | 来源 IP 不在白名单 |
| 403 | `read_only` | 只读模式拒绝了写操作 |
| 404 | `not_found` | 资源不存在 |
| 409 | `conflict` | 端口已被占用、重名、vkey 重复、隧道已在运行/未运行 |
| 413 | `payload_too_large` | 请求体超过 1MB |
| 429 | `rate_limited` | 触发 `api_rate_limit` |
| 503 | `api_disabled` | 没有配置 `api_key` |

## 接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/v1/health` | 探活，**无需认证** |
| GET | `/api/v1/status` | 仪表盘统计（与后台首页同一份数据） |
| GET | `/api/v1/tunnels` | 隧道列表，支持 `mode` `client_id` `search` `state` `page` `limit` |
| POST | `/api/v1/tunnels` | 创建隧道（默认立即启动） |
| GET | `/api/v1/tunnels/{id}` | 隧道详情，附 `warnings` 配置提醒 |
| PATCH | `/api/v1/tunnels/{id}` | 局部更新，只改传了的字段（`PUT` 等价） |
| DELETE | `/api/v1/tunnels/{id}` | 停止并删除 |
| POST | `/api/v1/tunnels/{id}/start` | 启动 |
| POST | `/api/v1/tunnels/{id}/stop` | 停止（保留配置） |
| GET | `/api/v1/clients` | 客户端列表，`include_vkey=true` 返回完整 vkey |
| POST | `/api/v1/clients` | 创建客户端，响应里带一次完整 vkey |
| GET | `/api/v1/clients/{id}` | 客户端详情 |
| PATCH | `/api/v1/clients/{id}` | 改备注、状态、限速、限额、vkey |
| DELETE | `/api/v1/clients/{id}` | 删除，存在隧道/域名时需 `cascade=true` |
| GET | `/api/v1/hosts` | 域名隧道列表 |
| POST | `/api/v1/hosts` | 新增域名隧道 |
| GET | `/api/v1/hosts/{id}` | 域名隧道详情 |
| DELETE | `/api/v1/hosts/{id}` | 删除域名隧道 |
| GET | `/api/v1/vpn/protocols` | VPN 协议能力表（承载方式、端口、限制） |
| POST | `/api/v1/vpn/plan` | 生成 VPN 服务端部署计划，只计算不落盘 |
| GET | `/api/v1/vpn/accounts` | VPN 账号列表（不含密码） |
| POST | `/api/v1/vpn/accounts` | 新增 VPN 账号 |
| PATCH | `/api/v1/vpn/accounts/{id}` | 改密码或启停用 |
| DELETE | `/api/v1/vpn/accounts/{id}` | 删除 VPN 账号 |
| GET | `/api/v1/vpn/sessions` | 在线客户端与流量 |
| POST | `/api/v1/vpn/sessions` | 边界机上报会话（记账脚本调用） |
| GET | `/api/v1/ai/status` | AI 反代状态：监听地址、上游、统计、最近请求 |

列表接口统一返回：

```json
{"ok": true, "data": {"items": [], "total": 0, "page": 1, "limit": 20}}
```

`limit` 默认 20，最大 200。`state` 取 `all` / `running` / `stopped`。

## 隧道字段

创建请求体（`POST /api/v1/tunnels`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `client_id` | int | 必填，隧道归属的客户端 |
| `mode` | string | `tcp` `udp` `socks5` `httpProxy` `ftp` `secret` `p2p` `file`，默认 `tcp` |
| `port` | int | 服务端公网端口，`secret`/`p2p` 忽略 |
| `target` | string | 内网目标 `host:port`，`socks5`/`file` 可空 |
| `remark` | string | 备注 |
| `status` | bool | 创建后是否立即启动，默认 `true` |
| `local_proxy` | bool | 目标是否由客户端本地解析（目标在客户端那侧） |
| `server_ip` | string | 监听地址，空表示所有网卡 |
| `ip_acl` | string | 允许访问的来源，逗号分隔；支持单 IP、CIDR、`192.168.1.*`；空则用全局 `allow_ip` |
| `ip_deny` | string | 拒绝的来源，优先级高于 `ip_acl` |
| `conn_rate` | int | 每个来源每秒新建连接上限，0 用全局值 |
| `auth_user` | string | TCP 隧道 Basic 认证用户名 |
| `auth_pass` | string | TCP 隧道 Basic 认证密码 |
| `tls_enable` | bool | TCP 隧道用 TLS 承载，访问者必须用 TLS 连接 |
| `tls_cert_file` | string | 隧道专用证书，需与 `tls_key_file` 成对出现；空则用 `bridge_cert_file` 或内建自签证书 |
| `tls_key_file` | string | 隧道专用私钥 |
| `local_path` | string | `file` 模式的本地目录 |
| `strip_pre` | string | `file` 模式的 URL 前缀 |
| `password` | string | `secret`/`p2p` 的密钥，其它模式忽略 |

`PATCH` 用同样的字段名，但都是可选的；未出现的字段保持原值。

返回体里**不会**出现 `password` 与 `auth_pass`，`auth_enabled` 只表示是否开启了认证。

几个约束：

- Basic 认证与 TLS 只对 `tcp` 生效，其它模式传了会 `400`。
- `ip_acl` / `ip_deny` 写错格式会 `400`，不会静默变成"不限制"。
- 同一模式族内端口不能重复（`tcp`/`udp` 可以共用同一个端口号）；端口被别的进程占用返回 `409`。
- 改 `port` / `mode` / `tls_*` / `local_path` 会重建监听，已有连接会断开；改 `ip_acl` / `auth_*` 不会断连。

## 示例：新建一个 3389 隧道

```bash
API=http://127.0.0.1:8080/api/v1
KEY=7f3c1a9e5b2d48c6a0e9f4b7d1c2e8a5

#1. 建客户端，拿到 vkey（只在这里返回一次完整值）
curl -s -X POST "$API/clients" \
  -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"remark":"办公网","max_tunnel_num":5}'
#{"ok":true,"data":{"id":2,"vkey":"febbktackhv6vweg", ...}}

#2. 建隧道：只允许公司出口 IP，开 Basic 认证 + TLS
curl -s -X POST "$API/tunnels" \
  -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{
        "client_id": 2,
        "mode": "tcp",
        "port": 33890,
        "target": "10.0.0.8:3389",
        "remark": "内网 RDP",
        "ip_acl": "203.0.113.10",
        "auth_user": "rdp",
        "auth_pass": "change-me",
        "tls_enable": true
      }'

#3. 停 / 起 / 删
curl -s -X POST "$API/tunnels/1/stop"  -H "Authorization: Bearer $KEY"
curl -s -X POST "$API/tunnels/1/start" -H "Authorization: Bearer $KEY"
curl -s -X DELETE "$API/tunnels/1"     -H "Authorization: Bearer $KEY"
```

PowerShell 里用 `Invoke-RestMethod`：

```powershell
$h = @{ Authorization = "Bearer $env:NPS_API_KEY" }
Invoke-RestMethod -Method Get -Uri "http://127.0.0.1:8080/api/v1/tunnels?state=running" -Headers $h
```

## 域名隧道

`POST /api/v1/hosts` 的字段：`client_id`、`host`（如 `app.example.com` 或 `*.example.com`）、`scheme`（`all`/`http`/`https`）、`location`、`target`、`remark`、`header`、`host_change`、`cert_file`、`key_file`、`local_proxy`。

域名隧道建好后立即对 http/https 代理入口生效，不需要启动。

## 客户端删除

```bash
#有隧道时会返回 409，避免误删
curl -X DELETE "$API/clients/2" -H "Authorization: Bearer $KEY"

#连同它名下的隧道与域名一起删
curl -X DELETE "$API/clients/2?cascade=true" -H "Authorization: Bearer $KEY"
```

## VPN 部署计划

`nps` 不实现 VPN 协议栈，这两个接口只负责「判定承载方式 + 生成服务端配置」。GRE（PPTP 数据面）和原生 ESP（IPsec 数据面）不是 TCP/UDP，隧道无法承载，这类协议会返回 `transport: edge-only` 且没有 `tunnels`；能走隧道的协议返回 `transport: nps-tunnel` 和要建的映射清单。

```bash
# 能力表
curl -s "$API/vpn/protocols" -H "Authorization: Bearer $KEY"

# 生成 IKEv2 计划（500 与 4500 两条 udp 隧道 + swanctl.conf）
curl -s -X POST "$API/vpn/plan" -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" \
  -d '{"protocol":"ikev2","public_host":"vpn.example.com","target":"192.168.1.10",
       "pool":"192.168.100.0/24","dns":"1.1.1.1,8.8.8.8",
       "users":[{"name":"alice","password":"s3cret"}]}'
```

请求字段：

| 字段 | 说明 |
| --- | --- |
| `protocol` | `socks5` `pptp` `l2tp` `ipsec` `ikev2` `sstp` |
| `public_host` | 客户端要连的公网域名/IP，证书默认也用它 |
| `target` | 内网 VPN 服务端地址 `host[:port]`，走隧道时必填 |
| `pool` | 分给客户端的地址池 CIDR，默认 `192.168.100.0/24` |
| `dns` | 下发给客户端的 DNS，最多两个 |
| `psk` | `ipsec` 必填；`l2tp` 的 IPsec 阶段也用这个 |
| `cert_cn` | 证书 CN，默认取 `public_host` |
| `users` | `pptp` `l2tp` `sstp` `ikev2` 需要，密码不回显；留空则用账号管理里对该协议有效的账号 |
| `report_url` | 会话上报地址，写进生成的记账脚本；留空则脚本里是占位值 |
| `report_key` | 上报用的 `api_key`，同样写进脚本；留空则取 `nps.conf` 的 `api_key`，两边都没有才写占位值 |

`/vpn/protocols` 的每项还带 `scene`（一句话适用场景）与 `recommended`（只标一个，后台据此排序与提示），是给后台页面用的说明字段，纯增量。

响应里的 `tunnels` 是待建映射，`files` 是配置文本（`path` + `content`），`steps` 是命令与顺序，`warnings` 是限制与坑。接口不写文件、不启动进程，`api_read_only=true` 时也能正常调用。

生成的配置按长期在线调过：`swanctl.conf` 带 `mobike`（IKEv2 换网不重连）、`dpd_delay`/`dpd_timeout`、`rekey_time`/`over_time`/`rand_time`（重协商摊开）；`accel-ppp.conf` 用 `verbose=0`、`thread-count=4`、`single-session=replace`，`steps` 里带 `logrotate`。走 `udp` 隧道时 `warnings` 会提示 nps 侧会话空闲 120 秒回收，客户端 NAT-T keepalive 不要关。

## VPN 账号与在线会话

`accel-pppd` 的会话在边界机上，nps 看不到，所以在线客户端与流量要靠上报。`/vpn/plan` 生成的 `nps-vpn-up.sh` / `nps-vpn-down.sh` 就是干这个的：

```bash
# 账号管理
curl -s -X POST "$API/vpn/accounts" -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" \
  -d '{"name":"alice","password":"Passw0rd!","protocol":"","remark":"笔记本"}'

curl -s -X PATCH "$API/vpn/accounts/1" -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" -d '{"disabled":true}'

curl -s -X PATCH "$API/vpn/accounts/1" -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" -d '{"password":"NextPass99!"}'

curl -s -X DELETE "$API/vpn/accounts/1" -H "Authorization: Bearer $KEY"

# 上报会话（脚本就是这么调的，也可用于自建监控）
curl -s -X POST "$API/vpn/sessions" -H "X-Api-Key: $KEY" \
  -H "Content-Type: application/json" \
  -d '{"protocol":"sstp","user":"alice","client_ip":"203.0.113.9",
       "vpn_ip":"192.168.100.2","rx_bytes":1048576,"tx_bytes":4194304}'

# 会话下线：结算这段流量并移出在线列表
curl -s -X POST "$API/vpn/sessions" -H "X-Api-Key: $KEY" \
  -H "Content-Type: application/json" \
  -d '{"protocol":"sstp","user":"alice","client_ip":"203.0.113.9",
       "rx_bytes":1048576,"tx_bytes":4194304,"closed":true}'

# 在线列表
curl -s "$API/vpn/sessions" -H "Authorization: Bearer $KEY"
```

账号字段：`name`（字母数字与 `_ . @ -`，同一协议下唯一）、`password`（8-64 位可打印 ASCII，不能有空格）、`protocol`（空=通用）、`remark`。密码只进不出，列表接口不返回。

会话上报的三种写法都收：单条对象、对象数组、`{"sessions":[...]}`。`key` 可省略，省略时按 `protocol|user|client_ip` 归并。上报不受 `api_read_only` 限制——只读模式管的是改配置，不是写会话数据。

会话超过 3 分钟没上报按离线处理，并把这段流量并进账号累计；重复 `closed` 不会重复累加。

## 安全建议

- `api_key` 用随机长串，和 `web_password` 分开，不要复用。
- 只在对内网或固定出口开放 API：配置 `api_allow_ip`，或干脆只监听 `127.0.0.1` 由反向代理转发。
- 自动化脚本只需要读数据时，把 `api_read_only=true` 打开。
- 公网暴露 3389/22 这类端口时，务必配 `ip_acl` + `auth_user`/`auth_pass`，必要时再开 `tls_enable`，否则扫描器会直接打到内网服务上（爆破会锁账号）。
