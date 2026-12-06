
# nps
![](https://img.shields.io/github/stars/ehang-io/nps.svg)   ![](https://img.shields.io/github/forks/ehang-io/nps.svg)
[![Gitter](https://badges.gitter.im/cnlh-nps/community.svg)](https://gitter.im/cnlh-nps/community?utm_source=badge&utm_medium=badge&utm_campaign=pr-badge)
![Release](https://github.com/ehang-io/nps/workflows/Release/badge.svg)
![GitHub All Releases](https://img.shields.io/github/downloads/ehang-io/nps/total)

[README](https://github.com/ehang-io/nps/blob/master/README.md)|[中文文档](https://github.com/ehang-io/nps/blob/master/README_zh.md)

nps是一款轻量级、高性能、功能强大的**内网穿透**代理服务器。目前支持**tcp、udp流量转发**，可支持任何**tcp、udp**上层协议（访问内网网站、本地支付接口调试、ssh访问、远程桌面，内网dns解析等等……），此外还**支持内网http代理、内网socks5代理（同一端口兼容 socks4 / socks4a）**、**p2p等**，并带有功能强大的web管理端。


## 背景
![image](https://github.com/ehang-io/nps/blob/master/image/web.png?raw=true)

1. 做微信公众号开发、小程序开发等----> 域名代理模式

2. 想在外网通过ssh连接内网的机器，做云服务器到内网服务器端口的映射，----> tcp代理模式

3. 在非内网环境下使用内网dns，或者需要通过udp访问内网机器等----> udp代理模式

4. 在外网使用HTTP代理访问内网站点----> http代理模式

5. 搭建一个内网穿透ss，在外网如同使用内网vpn一样访问内网资源或者设备----> socks5代理模式
## 特点
- 协议支持全面，兼容几乎所有常用协议，例如tcp、udp、http(s)、socks5、socks4/4a、p2p、http代理...
- 全平台兼容(linux、windows、macos、群辉等)，支持一键安装为系统服务
- 控制全面，同时支持服务端和客户端控制
- https集成，支持将后端代理和web服务转成https，同时支持多证书
- 操作简单，只需简单的配置即可在web ui上完成其余操作
- 展示信息全面，流量、系统信息、即时带宽、客户端版本等
- 扩展功能强大，该有的都有了（缓存、压缩、加密、流量限制、带宽限制、端口复用等等）
- 域名解析具备自定义header、404页面配置、host修改、站点保护、URL路由、泛解析等功能
- 服务端支持多用户和用户注册功能
- TCP 隧道支持 Basic 认证与 TLS 加密（认证在建立隧道前完成，可配合来源白名单防 3389 被爆破）
- 支持多服务端穿透，控制通道可选 tcp / kcp / tls
- FTP 隧道自动改写 PASV/EPSV 与 PORT/EPRT，被动模式与主动模式都能正常传文件
- SOCKS 隧道同时兼容 SOCKS5、SOCKS4 与 SOCKS4a，一个端口应付新老客户端
- 内置 VPN 部署计划：判定 SOCKS5 / PPTP / L2TP / IPsec / IKEv2 / SSTP 该怎么落地——能透传的给隧道清单，GRE / 原生 ESP 这类只能在边界机终结的直接生成 accel-pppd 与 strongSwan 配置
- 后台「VPN 服务」页可视化上述计划：选协议、填地址池与账号即出隧道清单、配置文件与客户端参数，可透传的协议一键跳到预填好的新建隧道表单

**没找到你想要的功能？不要紧，点击[进入文档](https://ehang-io.github.io/nps)查找吧**
## 快速开始

### 安装
> [releases](https://github.com/ehang-io/nps/releases)

下载对应的系统版本即可，服务端和客户端是单独的

### 服务端启动
下载完服务器压缩包后，解压，然后进入解压后的文件夹

- 执行安装命令

对于linux|darwin ```sudo ./nps install```

对于windows，管理员身份运行cmd，进入安装目录 ```nps.exe install```

- 默认端口

nps默认配置文件使用了80，443，8080，8024端口

80与443端口为域名解析模式默认端口（本机已跑 nginx 时请把这两项留空，见下方「与 Nginx 共存」）

8080为web管理访问端口

8024为网桥端口，用于客户端与服务器通信

- 启动

对于linux|darwin ```sudo nps start```

对于windows，管理员身份运行cmd，进入程序目录 ```nps.exe start```

```安装后windows配置文件位于 C:\Program Files\nps，linux和darwin位于/etc/nps```

**如果发现没有启动成功，可以查看日志(Windows日志文件位于当前运行目录下，linux和darwin位于/var/log/nps.log)**
- 访问服务端ip:web服务端口（默认为8080）
- 使用用户名和密码登陆（默认admin/123，正式使用一定要更改）
- 创建客户端

### 客户端连接
- 点击web管理中客户端前的+号，复制启动命令
- 执行启动命令，linux直接执行即可，windows将./npc换成npc.exe用cmd执行

如果需要注册到系统服务可查看[注册到系统服务](https://ehang-io.github.io/nps/#/use?id=注册到系统服务)

### 与 Nginx 共存（80/443 端口冲突）

`http_proxy_port` / `https_proxy_port` 是 nps 自己**直接监听**的域名代理入口，默认就是 80/443，
和同机 nginx 抢同一个口：谁后启动谁失败（nginx 侧是 `bind() to 0.0.0.0:80 failed (98: Address already in use)`）。
0.29.1 起端口被占用只会跳过这一项监听并打印原因，不再让 nps 整个进程退出，但要让两者都正常跑，二选一：

**A. nginx 占 80/443（推荐）** —— nps 只管隧道与后台：

```ini
# nps.conf：留空即不监听，域名代理交给 nginx
http_proxy_port=
https_proxy_port=
web_port=8080
```

```nginx
server {
    listen 80;
    server_name nps.example.com;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
```

内网服务的域名映射改用 tcp 隧道（`mode=tcp`，端口随意如 18001），nginx 再加一个 `server_name`
反代到 `127.0.0.1:18001` 即可。后台要挂到子路径时配 `web_base_url=/nps`，nginx 相应 `location /nps/`。

**B. nps 占 80/443** —— nginx 挪到别的端口，nps 用 `allow_local_proxy=true`（后台域名编辑里选「转发到服务端本地」）
把指定域名交回本地 nginx。适合只有 nps 一个入口、又想在服务端本地跑站点的场景。

**注意：** `api_allow_ip` 在 nginx 反代下看到的是代理地址（默认 `127.0.0.1`），按代理所在机器填写。

### 安全加固（升级必读）

旧版本有四条靠「默认值 / 空值」就能打通的入口，0.29.0 起全部改掉，行为变化如下：

| 配置 | 旧行为 | 现在的行为 |
| --- | --- | --- |
| `auth_key` 留空 | 签名退化成 `md5(timestamp)`，配合 `/auth/gettime` 即可免登录进后台 | 留空即关闭这条路径。想用签名登录/调旧接口，必须配一个足够随机的 `auth_key` |
| `auth_crypt_key` 用默认值 | `/auth/getauthkey` 任何人都能取回 auth_key 密文，默认密钥一解就是明文 | 默认值（`1234567812345678` 等）直接拒绝响应，改为输出随机 IV |
| 来源 IP | `/auth/getauthkey` 对全网开放 | 只对 `auth_ip` 开放，留空时仅允许本机回环 |
| `public_vkey` 是弱口令 | 拿到 `123` 就能连上网桥，接管该客户端的全部公网端口 | 少于 8 位或命中弱口令表时启动即禁用该模式并打印错误 |

升级检查清单：

```ini
# nps.conf
web_password=<改成强口令>            # 默认 admin/123
auth_key=<随机串>                    # 用签名接口才需要；不用就保持留空
#auth_crypt_key=<16 位随机串>        # 只有需要 /auth/getauthkey 时才配
#auth_ip=127.0.0.1,10.0.0.0/8
#public_vkey=<至少 8 位随机串>       # 不需要配置文件模式就留空
```

`web_password`、`auth_key`、`public_vkey` 这些值不要复用示例里的 `123`、`test`，`nps` 启动时会对 `public_vkey` 做强校验，其它值请在后台「设置」页点「生成」按钮生成。

### FTP 隧道（被动模式 + 主动模式）
FTP 的文件数据走另一条临时协商出来的数据连接，只转发控制通道只能登录、不能传文件。
`mode=ftp`（内网目标端口是 21 的 tcp 隧道也会自动按这个处理）会把 PASV/EPSV 与
PORT/EPRT 报文里的地址改写成「服务端公网地址 + 中继端口」，数据连接再经隧道回到真正的对端：

```ini
# nps.conf
ftp_public_ip=203.0.113.7      # 对外通告的地址，留空取 external_ip
ftp_pasv_ports=40000-40050      # 被动模式中继端口，记得在安全组整段放行
ftp_active_ports=40100-40150    # 主动模式中继端口，留空则复用上面那段
ftp_relay_timeout=60            # 中继端口等不到数据连接就释放（秒）
ftp_alg=auto                    # off 表示只改写 mode=ftp 的隧道
```

```bash
curl -s -X POST http://127.0.0.1:8080/api/v1/tunnels \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"client_id":2,"mode":"ftp","port":21,"target":"10.0.0.8:21"}'
```

客户端执行 `AUTH TLS`（显式 FTPS）后控制通道加密，这条会话会自动停止改写并记一条日志；
需要加密时用隧道级 TLS（`tls_enable`）承载控制通道。细节见 `docs/feature.md`「FTP 数据通道」。

### 多服务端穿透
同一个内网服务可以同时挂到多个 nps 节点，每个节点独立建链、独立重连：

```bash
./npc -server=nps-a.example.com:8024,nps-b.example.com:8024 -vkey=<客户端vkey> -type=tcp
```

```ini
# npc.conf
[common]
server_addr=nps-a.example.com:8024,nps-b.example.com:8024
conn_type=tcp
vkey=<这个客户端的 vkey，从服务端客户端列表复制>
```

各节点需使用相同的 `public_vkey`；第一个地址是主节点，`npc status` 只查询它。
服务端若没配 `public_vkey`（0.29.0 起默认留空），这条命令要用服务端为具体客户端生成的 vkey，
而不是一个自己编的短口令。

### REST API
`/api/v1` 提供隧道、客户端、域名与状态的接口，默认关闭：先在 `nps.conf` 配置 `api_key`
并重启，请求头带 `Authorization: Bearer <key>`。完整字段与错误码见 `docs/restapi.md`。

需要 **0.26.13 及以上**的服务端二进制：旧版本没有这些路由，任何 `/api/v1/*` 都返回
`404`（`/api/v1/health` 除外，它同样 404）。判定方法是看响应状态码：`404` 说明二进制
太旧需要升级，`503 api_disabled` 才是「没配 api_key」。

### 客户端 REST API
`npc` 也能开一个本地管理 API，用来查每个服务端的连接状态、增删服务端、改 `vkey` / `conn_type` 并热重连：

```bash
./npc -server=nps.example.com:8024 -vkey=<客户端vkey> -api_addr=127.0.0.1:8089 -api_key=change-me
curl -s -H "X-Api-Key: change-me" http://127.0.0.1:8089/api/v1/status
```

配置文件模式（`npc.conf`）下改服务端列表会写回 `[common]` 的 `server_addr`，注释与隧道段原样保留；
命令行模式只在内存生效。接口与字段见 `docs/npcapi.md`。

### p2p 模式
p2p 需要服务端同时配 `p2p_ip`（公网地址）与 `p2p_port`（起始端口，占用 `p2p_port ~ p2p_port+2` 三个 UDP 端口）：

```ini
# nps.conf
p2p_ip=公网地址
p2p_port=6000
```

未配置时服务端不会开启 p2p，客户端日志会给出 `p2p is not enabled on this server, set p2p_port (and p2p_ip) in nps.conf`，此时走服务端中转，隧道本身仍可用。
`p2p_ip` 留空会依次回退到 `public_ip`、`external_ip`；两者也都为空才会报错。

### 代理与 VPN 隧道
`nps` 不做 VPN 协议栈，它提供的是「把内网出口搬到公网端口」的能力，公网端口上能看到什么协议取决于隧道模式：

| 隧道模式 | 公网端口上的协议 | 说明 |
| --- | --- | --- |
| `tcp` / `udp` | 任意 TCP / UDP | 承载 WireGuard（UDP）、OpenVPN 等一切跑在 TCP/UDP 上的协议 |
| `socks5` | SOCKS5 + SOCKS4 + SOCKS4a | 同一端口三种都收，账号密码可选 |
| `httpProxy` / `https` | HTTP / HTTPS 代理 | 域名与端口代理 |

- **WireGuard**：只跑 UDP。把内网机器（或服务端本机）的 UDP 端口用 `mode=udp` 隧道映射出来，peer 配 WireGuard 服务端公网地址即可；`nps` 不解析报文，密钥与 peer 配置仍在 WireGuard 侧。
- **PPTP**：控制连接是 TCP 1723，数据面走 GRE（IP 协议 47）。GRE 既不是 TCP 也不是 UDP，隧道载不动它，因此需要公网侧机器有真实 IP 并放行 GRE——这种场景请直接把 PPTP 服务端放在边界机上，`nps` 无法中转。具体做法与替代方案见下面的 [VPN 服务端](#vpn-服务端socks5--pptp--l2tp--ipsec--ikev2--sstp)。
- **SOCKS / SOCKS5**：`mode=socks5` 的端口同时兼容三种 SOCKS 版本，客户端写 `socks4`、`socks4a`、`socks5` 都能连；不填账号密码时不做认证。这就是 `nps` 自己终结的那一层，不需要边界机也不需要额外服务端。

```bash
# 建一个 socks5 隧道：1080 端口，target 留空表示按客户端请求的目标地址出网
curl -s -X POST http://127.0.0.1:8080/api/v1/tunnels \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"client_id":2,"mode":"socks5","port":1080}'
```

客户端侧把代理填成 `服务端IP:1080`（需要远端解析域名时用 `socks5h://`），出口就是该隧道绑定的客户端所在内网。

### VPN 服务端（SOCKS5 / PPTP / L2TP / IPsec / IKEv2 / SSTP）
`nps` 仍然不实现 VPN 协议栈——GRE 与原生 ESP 既不是 TCP 也不是 UDP，隧道里没有能装下它们的封装——但它能算清每个协议该怎么落地，并把服务端配置生成出来。

#### 五分钟上手

只想先把 VPN 连上，按这三步走，别的参数全部用默认值：

1. **加账号**：**穿透管理 → VPN 服务 → 账号管理**，填用户名和密码（8 位以上）保存。可以加多个，也能只给某个协议用。
2. **生成计划**：切到**部署计划**，点一个协议（不知道选哪个就选带「推荐」标记的 SSTP），填客户端要连的地址（如 `vpn.example.com`），点「生成部署计划」。
3. **照抄结果**：右栏从上到下就是答案——建哪条隧道、客户端填什么、边界机上依次执行什么、哪些坑不能踩。隧道那列点「新建隧道」会带着端口和目标跳过去，配置文件点「复制」直接拿走。

下面三样已经替你填好，不用管：客户端地址池（`192.168.100.0/24`）、下发的 DNS（`1.1.1.1,8.8.8.8`）、会话上报的地址与密钥（当前后台地址 + `nps.conf` 的 `api_key`）。要改再展开「高级选项」。

唯一需要提前准备的是**边界机**：SSTP / L2TP 要一台内网 Linux 装 accel-pppd，IKEv2 / IPsec 要装 strongSwan；SOCKS5 什么都不用装，`nps` 自己就是服务端。

后台入口：**穿透管理 → VPN 服务**，分四页：

| 页 | 用途 |
| --- | --- |
| 概览 | 在线客户端、启用账号、会话流量，以及协议承载矩阵 |
| 账号管理 | 多账号增删改：可只给某个协议用，可停用，可改密码 |
| 在线客户端 | 谁在线、从哪个地址来、分到哪个地址、连了多久、上下行与速率 |
| 部署计划 | 选协议填参数，出隧道清单、服务端配置、会话上报脚本与操作步骤 |

| 协议 | 数据面 | 承载方式 | 服务端实现 |
| --- | --- | --- | --- |
| `socks5` | SOCKS5 / SOCKS4 / SOCKS4a（TCP） | 一条 `mode=socks5` 隧道，`nps` 自己终结 | nps 内置，无需额外部署 |
| `sstp` | TLS 上的 PPP（TCP 443） | 一条 `mode=tcp` 隧道透传 | accel-pppd |
| `ikev2` | IKE UDP 500 + ESP over UDP 4500 | 两条 `mode=udp` 隧道 | strongSwan |
| `l2tp` | L2TP UDP 1701 + IPsec NAT-T 4500 | 三条 `mode=udp` 隧道 | accel-pppd + strongSwan |
| `pptp` | GRE（IP 协议 47） | 无法透传，边界机终结 | accel-pppd |
| `ipsec` | 原生 ESP（IP 协议 50） | 无法透传，边界机终结 | strongSwan |

`socks5` 是唯一不需要额外服务端的协议：它既不用账号文件也不用地址池，部署计划里填的 `pool` / `dns` / `psk` 对它无效，出口由隧道绑定的客户端决定（`target` 留空）。

账号存在 `conf/vpn_accounts.json`（`0600`），密码只进不出：页面与接口都只显示「已设置」，不会回显明文。账号可以限定协议（留空表示全部协议通吃），停用后生成配置时不再带上它。

```bash
# 加账号（也可以直接在后台「账号管理」里点）
curl -s -X POST http://127.0.0.1:8080/api/v1/vpn/accounts \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"name":"alice","password":"Passw0rd!","remark":"笔记本"}'

# 每个协议的端口要求与限制说明
curl -s -H "Authorization: Bearer $API_KEY" http://127.0.0.1:8080/api/v1/vpn/protocols

# 生成 SSTP 部署计划：隧道清单 + accel-ppp.conf + 上报脚本 + 操作步骤 + 提示
# users 留空则自动用账号管理里对该协议有效的账号
curl -s -X POST http://127.0.0.1:8080/api/v1/vpn/plan \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"protocol":"sstp","public_host":"vpn.example.com","target":"192.168.1.10:443",
       "pool":"192.168.100.0/24","report_url":"http://nps.example.com:8080",
       "report_key":"'"$API_KEY"'"}'
```

返回的 `tunnels` 是要在 `nps` 上建的映射，`files` 是可直接落盘的配置文本，`steps` 是命令与顺序，`warnings` 列出容易踩的坑。接口只计算、不落盘也不启动进程：写 `/etc` 和重启服务需要 root，交给部署脚本更合适。

#### 在线客户端与流量是怎么来的

PPP 会话在边界机的 accel-pppd 里，`nps` 看不到，所以由 accel-pppd 的 `ip-up` / `ip-down` 脚本把数据报回来：

1. 部署计划会额外生成 `/usr/local/bin/nps-vpn-up.sh` 与 `nps-vpn-down.sh`，`[ppp]` 段的 `ip-up` / `ip-down` 已经指向它们。
2. 上线脚本 fork 到后台后立刻退出（accel-pppd 等它返回才继续建会话），之后每 30 秒读一次 `/sys/class/net/<iface>/statistics/{rx,tx}_bytes`，POST 到 `/api/v1/vpn/sessions`。
3. 下线脚本报一次 `closed`，这段流量并进账号的累计总计。
4. 超过 3 分钟没有上报按离线清理，同样结算流量；重复 `closed` 不会重复累加。

上报地址与密钥不用手工改：部署计划会把**当前访问后台的地址**和 `nps.conf` 里的 `api_key` 直接写进两个脚本。只有后台还没配 `api_key` 时脚本里才会留占位值 `YOUR_API_KEY`，这时在线数一直是 0——先在**系统设置**里生成一个即可；也可以在部署页的「高级选项」里单独填一个上报密钥。

strongSwan 没有 `ip-up` 这类钩子，IKEv2/IPsec 的在线客户端需要自己在边界机轮询 `swanctl --list-sas` 后 POST 到同一个接口；部署计划里会给出这条提示。

#### 三个最常踩的坑

- **证书 SAN**：SSTP 与 IKEv2 的证书必须覆盖客户端实际连接的地址，不一致时 Windows 直接报证书无效，不会降级。
- **PPTP 只放行 1723**：GRE 没有端口，防火墙要按 IP 协议 47 放行，否则「拨号成功但打不开网页」。
- **IKEv2 只映射 500**：NAT 后面的客户端一定走 NAT-T，缺 4500 就是协商成功、数据不通。

PPTP 客户端在 NAT 后面时 GRE 大概率被丢弃，多客户端尤其明显；需要老设备兼容就用 `sstp`（Windows 自带客户端），新客户端直接用 `ikev2`。

#### 资源占用与长时间在线

生成的配置默认按「长期挂着」调过，不用自己再补：

- **strongSwan 侧**：`mobike = yes` 让客户端换网（Wi-Fi ↔ 4G）时 SA 跟着迁移而不是整条重连；`dpd_delay=30s` / `dpd_timeout=90s` 判定掉线，死 SA 不会长期占着地址池；IKE SA 4 小时、子 SA 1 小时重协商，`over_time` / `rand_time` 把重协商摊开，避免一批客户端同时重协商把 CPU 顶上去。
- **accel-pppd 侧**：`verbose=0`（连接数上千后写会话日志的开销很明显，排查时才临时改 1）；`thread-count` 默认 4，几十个客户端的小机器调到 2 更省内存；`single-session=replace` 让同账号重复拨号替换旧会话，多设备共用账号需要改成 `allow` 或给每台设备单独开账号。
- **隧道侧**：`mode=udp` 按来源地址维护会话，空闲 120 秒回收；单任务同时处理的报文有上限（1024），超出按 UDP 语义丢包，不会让 goroutine 随流量无限增长。**不要关掉客户端的 NAT-T keepalive**（Windows 与 strongSwan 默认 20~30 秒一次）：SA 建成后数据面可能长时间安静，keepalive 停了映射就会被回收，客户端下次发包只能重连。
- **0.30.0 修掉的一个老问题**：此前任何安静 5 秒的连接都会被客户端侧收尾逻辑掐断（包括 SSH、RDP、数据库这类空闲长连接，以及 UDP 隧道映射）。现在只有「一个方向已经结束」时才按空闲收尾，安静不再等于断开。
- 计划里的 `steps` 会带上 `logrotate` 配置：`/var/log/accel-ppp` 长期不轮转会写满磁盘。

### AI 反向代理（OpenAI 接口 + Gemini 上游）

后台「AI 反代」页可以把 Gemini 包装成 OpenAI 兼容接口，客户端（Cursor、Cherry Studio、Continue、脚本里的 openai SDK）只要改 `base_url` 就能用，不用改代码。

```ini
# nps.conf —— 留空 ai_proxy_port 就是关闭
ai_proxy_port=8081
ai_proxy_upstream=https://generativelanguage.googleapis.com
ai_proxy_key=AIza...                       # Gemini API Key
ai_proxy_token=sk-nps-xxxx                 # 客户端用 Authorization: Bearer 出示
ai_proxy_allow_ip=127.0.0.1,192.168.0.0/16 # 来源白名单
ai_proxy_model=gemini-2.5-flash            # 认不出的模型名落到这里
```

同一个端口两种入口：

- `/v1/chat/completions`、`/v1/models`：OpenAI 格式，内部翻译成 Gemini 的 `generateContent`，支持 `stream`、`tools`（函数调用）、图片 data URL、`temperature` / `top_p` / `max_tokens` / `stop`。
- `/v1beta/*`：原样反代到上游，给官方 Gemini SDK 用，nps 只补 key。

```bash
curl http://nps-host:8081/v1/chat/completions \
  -H "Authorization: Bearer sk-nps-xxxx" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"你好"}],"stream":true}'
```

几个要点：

- **模型别名**：客户端写死的 `gpt-4o`、`gpt-4`、`claude-3-5-sonnet` 等内置映射到 `gemini-2.5-flash` / `gemini-2.5-pro`，可用 `ai_proxy_model_map=gpt-4o=gemini-2.5-pro` 覆盖；`gemini-*` 原样透传。
- **鉴权**：`ai_proxy_token` 与上游 key 共用 `Authorization` 头，所以两者同时配置时上游 key 必须写在 `nps.conf` 里（只配 token 不配 key 会在启动时被拒绝）。
- **来源限制**：`ai_proxy_allow_ip` 支持单个 IP / CIDR / 前缀通配；两个都没配时等于任何人都能白用你的 key。
- **后台页**：显示监听地址、上游、是否有令牌、请求总数 / 失败 / 进行中 / token 用量，以及每条请求的来源 IP、模型、状态、耗时（5 秒刷新）。
- **端口冲突**：绑不上端口只打一行日志，nps 其余功能照常；不配 `ai_proxy_port` 时完全不启动。

### 配置
- 客户端连接后，在web中配置对应穿透服务即可
- 更多高级用法见[完整文档](https://ehang-io.github.io/nps/)

## 持续集成
仓库自带两个 GitHub Actions 工作流，都在 `.github/workflows/` 下：

| 工作流 | 触发条件 | 内容 |
| --- | --- | --- |
| `ci.yml` | push / PR 到 `master`、`main`，或手动 Run workflow | build、vet、单测、race 检测、npc SDK（cgo）编译，外加 12 个目标的交叉编译 |
| `release.yml` | 发布 Release（`types: [published]`） | 打包 34 个发行包并上传到 Release，另含 Android、群晖 spk 与 Docker 镜像 |

`ci.yml` 的构建范围是 `bridge/ client/ lib/ server/ web/ cmd/`，不含 `gui/`——桌面端依赖 fyne + OpenGL/X11 头文件，走本地或 `build.sh` 的桌面构建流程。

Fork 之后第一次使用需要手动开启：进入仓库 **Actions** 页，点 **I understand my workflows, go ahead and enable them**。工作流文件是空的或路径不在 `.github/workflows/` 下时，Actions 列表里不会出现任何条目。

## 贡献
- 如果遇到bug可以直接提交至dev分支
- 使用遇到问题可以通过issues反馈
- 项目处于开发阶段，还有很多待完善的地方，如果可以贡献代码，请提交 PR 至 dev 分支
- 如果有新的功能特性反馈，可以通过issues或者qq群反馈
