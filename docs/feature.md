# 扩展功能
## 缓存支持
对于web站点来说，一些静态文件往往消耗更大的流量，且在内网穿透中，静态文件还需到客户端获取一次，这将导致更大的流量消耗。nps在域名解析代理中支持对静态文件进行缓存。

即假设一个站点有a.css，nps将只需从npc客户端读取一次该文件，然后把该文件的内容放在内存中，下一次将不再对npc客户端进行请求而直接返回内存中的对应内容。该功能默认是关闭的，如需开启请在`nps.conf`中设置`http_cache=true`，并设置`http_cache_length`（缓存文件的个数，消耗内存，不宜过大，0表示不限制个数）

## 数据压缩支持

由于是内网穿透，内网客户端与服务端之间的隧道存在大量的数据交换，为节省流量，加快传输速度，由此本程序支持SNNAPY形式的压缩。


- 所有模式均支持数据压缩
- 在web管理或客户端配置文件中设置


## 加密传输

如果公司内网防火墙对外网访问进行了流量识别与屏蔽，例如禁止了ssh协议等，通过设置 配置文件，将服务端与客户端之间的通信内容加密传输，将会有效防止流量被拦截。
- nps现在默认每次启动时随机生成tls证书，用于加密传输



## 站点保护
域名代理模式所有客户端共用一个http服务端口，在知道域名后任何人都可访问，一些开发或者测试环境需要保密，所以可以设置用户名和密码，nps将通过 Http Basic Auth 来保护，访问时需要输入正确的用户名和密码。


- 在web管理或客户端配置文件中设置

## host修改

由于内网站点需要的host可能与公网域名不一致，域名代理支持host修改功能，即修改request的header中的host字段。

**使用方法：在web管理中设置**

## 自定义header

支持对header进行新增或者修改，以配合服务的需要

## 404页面配置
支持域名解析模式的自定义404页面，修改/web/static/page/error.html中内容即可，暂不支持静态文件等内容

## 流量限制

支持客户端级流量限制，当该客户端入口流量与出口流量达到设定的总量后会拒绝服务
，域名代理会返回404页面，其他代理会拒绝连接,使用该功能需要在`nps.conf`中设置`allow_flow_limit`，默认是关闭的。

## 带宽限制

支持客户端级带宽限制，带宽计算方式为入口和出口总和，权重均衡,使用该功能需要在`nps.conf`中设置`allow_rate_limit`，默认是关闭的。

## 负载均衡
本代理支持域名解析模式和tcp代理的负载均衡，在web域名添加或者编辑中内网目标分行填写多个目标即可实现轮训级别的负载均衡

## 端口白名单
为了防止服务端上的端口被滥用，可在nps.conf中配置allow_ports限制可开启的端口，忽略或者不填表示端口不受限制，格式：

```ini
allow_ports=9001-9009,10001,11000-12000
```

## 端口范围映射
当客户端以配置文件的方式启动时，可以将本地的端口进行范围映射，仅支持tcp和udp模式，例如：

```ini
[tcp]
mode=tcp
server_port=9001-9009,10001,11000-12000
target_port=8001-8009,10002,13000-14000
```

逗号分隔，可单个或者范围，注意上下端口的对应关系，无法一一对应将不能成功
## 端口范围映射到其他机器
```ini
[tcp]
mode=tcp
server_port=9001-9009,10001,11000-12000
target_port=8001-8009,10002,13000-14000
target_ip=10.1.50.2
```
填写target_ip后则表示映射的该地址机器的端口，忽略则便是映射本地127.0.0.1,仅范围映射时有效

## KCP协议支持

在网络质量非常好的情况下，例如专线，内网，可以开启略微降低延迟。如需使用可在nps.conf中修改`bridge_type`为kcp
，设置后本代理将开启udp端口（`bridge_port`）

注意：当服务端为kcp时，客户端连接时也需要使用相同配置，无配置文件模式加上参数type=kcp,配置文件模式在配置文件中设置tp=kcp

## 域名泛解析
支持域名泛解析，例如将host设置为*.proxy.com，a.proxy.com、b.proxy.com等都将解析到同一目标，在web管理中或客户端配置文件中将host设置为此格式即可。

## URL路由
本代理支持根据URL将同一域名转发到不同的内网服务器，可在web中或客户端配置文件中设置，此参数也可忽略，例如在客户端配置文件中

```ini
[web1]
host=a.proxy.com
target_addr=127.0.0.1:7001
location=/test
[web2]
host=a.proxy.com
target_addr=127.0.0.1:7002
location=/static
```
对于`a.proxy.com/test`将转发到`web1`，对于`a.proxy.com/static`将转发到`web2`

## 限制ip访问
如果将一些危险性高的端口例如ssh端口暴露在公网上，可能会带来一些风险，本代理支持限制ip访问。

**使用方法:** 在配置文件nps.conf中设置`ip_limit`=true，设置后仅通过注册的ip方可访问。

**ip注册**：

**方式一：**
在需要访问的机器上，运行客户端

```
./npc register -server=ip:port -vkey=公钥或客户端密钥 time=2
```

time为有效小时数，例如time=2，在当前时间后的两小时内，本机公网ip都可以访问nps代理.

**方式二：**
此外nps的web登陆也可提供验证的功能，成功登陆nps web admin后将自动为登陆的ip注册两小时的允许访问权限。


**注意：** 本机公网ip并不是一成不变的，请自行注意有效期的设置，同时同一网络下，多人也可能是在公用同一个公网ip。

## 穿透端口的来源白名单（推荐给 3389 等端口用）
`ip_limit` 是“注册后才能连”的弱限制，端口本身仍然对全公网可达：扫描器只要能建 TCP 连接，
就能把请求一路转给内网的 3389，Windows 的账户锁定策略会因此被爆破触发（连续失败若干次即锁定账号）。

来源白名单在监听层就拦住非法来源：非白名单地址的连接在读取第一个字节前就关闭（并发送 RST），
扫描器看不到真实服务的 banner，爆破请求根本到不了内网。

**全局默认值（nps.conf，可被单个隧道覆盖）**

```
#单个 ip、CIDR、前缀通配，逗号分隔
allow_ip=1.2.3.4,10.0.0.0/8,192.168.1.*
deny_ip=8.8.8.8
#每个来源 ip 每秒允许的新建连接数，超出后封禁 tunnel_ban_seconds 秒；不填表示不限速
tunnel_conn_rate=10
tunnel_conn_window=1
tunnel_ban_seconds=600
```

**单个隧道**：web 新建/编辑隧道时填写“允许访问的 IP”“拒绝访问的 IP”“单 IP 连接速率”，
优先级高于 nps.conf 的全局值。对 `tcp`、`socks5`、`udp`、`http正向代理` 生效。

`deny_ip` 优先于 `allow_ip`；两者都留空表示不做来源限制（保持原有行为）。
被拦截的连接只按 10 秒一条的摘要写入 debug 日志，不会刷爆日志文件。
## TCP 隧道的 Basic 认证与 TLS（隧道级）
来源白名单解决“谁能连”，这一节解决“连上的人能不能用”和“链路是否明文”。两者都作用在
建立隧道之前，可以叠加使用。

**隧道字段**

```
auth_user=visitor       # 留空表示不认证
auth_pass=change-me
tls=true                # 该端口只接受 TLS 连接
tls_cert_file=conf/a.pem # 可选，缺省用 bridge_cert_file，再缺省用内建自签证书
tls_key_file=conf/a.key
```

web 后台的 TCP 隧道新增/编辑页有同名字段，隧道级配置优先于全局。

**处理顺序**（`server/proxy/tcp.go` 的 accept 回调）

1. 来源守卫检查（`allow_ip` / `deny_ip` / 连接速率），不通过直接 RST；
2. `tls=true` 时做 TLS 握手（10 秒超时），失败直接断开；
3. `auth_user`/`auth_pass` 非空时做一次 Basic 认证（10 秒超时），失败按形态回 401 或 `AUTH FAILED`，
   首包既不是 HTTP 也不是认证帧时静默 RST；
4. 认证通过才占用客户端连接数并向内网发起转发，认证帧之外已读到的字节通过 `preReadConn`
   回放给目标，不影响协议本身。

**三种握手**

- 行协议：`AUTH Basic <base64(user:pass)>`
- HTTP CONNECT：`CONNECT host:port HTTP/1.1` + `Proxy-Authorization: Basic ...`，通过后回
  `200 Connection established`，适合 stunnel / ncat --proxy
- 普通 HTTP 请求：`Authorization: Basic ...`，认证头在转发前被剥离

**桥接通道 TLS**

`bridge_type=tls` 让客户端到服务端的控制通道也走 TLS，证书同样取
`bridge_cert_file` / `bridge_key_file`（缺省内建自签，带 `localhost` / `127.0.0.1` SAN）。
客户端用 `conn_type=tls`（或 `npc -type=tls`），默认不校验自签证书，`tls_verify=true` 可打开校验。
`bridge_port` 与 web/https 端口复用时（pmux）不支持 tls 桥接，会直接报错，换独立端口即可。
## 常见端口优化（3389 / 22 / 21 / 80 / 443）
内网穿透 90% 的用途就是把 3389(RDP)、22(SSH)、21(FTP)、80/443(Web) 暴露到公网，
它们的握手特征完全不同，一套参数硬套一定出问题。nps 内置了一张端口画像表
（`lib/common/portprofile.go`），在建立隧道时自动套用：

| 端口 | 协议特征 | 首字节守卫 | 失效连接回收 |
| --- | --- | --- | --- |
| 3389 / 22 / 23 | 客户端先说话 | 15s 内无数据即关闭 | TCP_USER_TIMEOUT 2 分钟 |
| 80 / 443 / 8080 / 8443 | 客户端先发请求 | 同上 | 2 分钟 |
| 5900 / 5901 | VNC，客户端先说话 | 同上 | 2 分钟 |
| 21 / 20（FTP） | **服务端先发 220** | 跳过，绝不等待 | 5 分钟 |
| 3306（MySQL） | **服务端先发握手包** | 跳过 | 5 分钟 |
| 其他端口 | 未知 | 默认不等待 | 5 分钟 |

**首字节守卫**：RDP/SSH/HTTP 都是客户端先发数据，端口扫描器连上之后往往什么都不发
（只等 banner）。这类连接以前会一直挂着，既占用客户端连接数又暴露端口真实状态；
现在会在建立隧道之前等一次首包，超时即关闭，而且**不会触达内网目标**。

```
# nps.conf，默认 15 秒，设为 0 关闭
first_byte_timeout=15
```

判定顺序：先看公网端口，公网端口没命中画像表时回退看内网目标端口
（例如公网 13389 → 内网 3389 同样生效）。FTP、MySQL 这类“服务端先说话”的协议自动跳过。

**失效连接回收（Linux）**：RDP 客户端拔网线/切 Wi-Fi 后连接不会正常关闭，
服务端会一直往不可达的对端重传，默认十几分钟才失败，期间协程与 fd 都占着。
nps 在 Linux 上对每条隧道连接设置 `TCP_USER_TIMEOUT`（交互类 2 分钟），
让失效会话尽快释放；Windows/macOS 没有等价选项，靠 KeepAlive（30 秒）处理。

**其他配套**：公网侧与内网侧连接都开 `TCP_NODELAY`（小包即时下发）、`SO_KEEPALIVE`
（NAT/安全组 5~10 分钟回收空闲条目的问题），半关闭（`CloseWrite`）保证
“请求发完就 shutdown(SHUT_WR)”的客户端仍能收完响应（见 `lib/common/closewrite.go`）。

## FTP 数据通道（被动模式 + 主动模式）
FTP 是唯一一个「控制通道通了还不算通」的常见协议：文件内容走另一条数据连接，
而这条连接的地址和端口是由控制通道里的报文临时协商的。

| 模式 | 协商方向 | 原始报文里的地址 | 不改写的结果 |
| --- | --- | --- | --- |
| 被动 PASV/EPSV | 服务端 → 客户端 | 内网 IP + 随机端口 | 公网客户端连不上，卡在 `150` 之后 |
| 主动 PORT/EPRT | 客户端 → 服务端 | 客户端自己的地址 | 内网 FTP 连不到这个地址 |

nps 在 `mode=ftp` 的隧道上（`mode=tcp` 且内网目标端口是 21 的隧道默认也按这个处理）
把两类报文里的地址统一改成**服务端公网地址 + 中继端口**，数据连接进来后再经隧道
送到真正的对端：

```
227 Entering Passive Mode (10,0,0,8,196,130)   内网 FTP 的原始回答
227 Entering Passive Mode (203,0,113,7,156,65)  nps 改写后，156*256+65 = 40001
```

```ini
# nps.conf
#对外通告的地址，留空则用 external_ip，再为空则用控制连接的本地地址
ftp_public_ip=203.0.113.7
#被动模式中继端口范围（建议在安全组/防火墙里整段放行）
ftp_pasv_ports=40000-40050
#主动模式中继端口范围，留空则复用被动范围
ftp_active_ports=40100-40150
#中继端口等不到数据连接就释放（秒）
ftp_relay_timeout=60
#auto：tcp 隧道打到 21 端口也自动改写；off：只改写 mode=ftp 的隧道
ftp_alg=auto
```

后台「FTP 隧道」页面或 REST API 都能创建：

```bash
curl -s -X POST http://127.0.0.1:8080/api/v1/tunnels \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"client_id":2,"mode":"ftp","port":21,"target":"10.0.0.8:21"}'
```

几点行为说明：

- 中继端口每个数据连接用一个，传输结束即释放；同一控制连接同时最多保留 `ftp_max_relay` 个
  （默认 32），超出时回收最早的那个。多线程客户端（lftp 默认 5 条、FileZilla 可配到 10 条）
  会同时占多个中继端口，上限过小会把还在等数据连接的中继端口回收掉，并发传输随机失败
- 中继端口上的数据连接同样受隧道的来源白名单约束（`ip_acl` / `deny_ip`）：被动模式要求与
  控制连接同源，主动模式由内网 FTP 服务发起、只判黑名单
- 配了 `ftp_pasv_ports` 却整段都被占用时，中继直接失败并记 warn，**不会**偷偷换成随机端口 ——
  随机高位端口几乎不可能在云安全组里放行，静默降级只会让客户端连上去后一直卡在 `150`。
  只有完全没配范围时才用随机端口，并在启动时提示一次
- `EPSV` 只通告端口不带地址，因此服务端没有可用公网 IPv4（纯 IPv6 或多层 NAT）时被动模式
  仍可用于支持 `EPSV` 的客户端，`PASV` / `PORT` / `EPRT` 才需要 `ftp_public_ip`
- 少数 FTP 服务的 `227` 是多行响应（`227-...`）或不带括号，这两种写法同样会被识别并改写
- 被动模式的内网目标固定用**隧道目标地址 + FTP 通告的端口**，因为很多 FTP 服务的
  PASV 回答里是 `0.0.0.0` 或者另一块网卡的内网地址
- 主动模式只有当客户端通告的地址在内网一侧可达时才成功（客户端在 NAT 后面、通告的是
  私网地址时本来就无法主动模式，这是 FTP 协议的限制）；失败只记一条 warn，不影响控制通道
- 客户端执行 `AUTH TLS`（显式 FTPS）后控制通道变加密，这条会话的改写会自动停掉并记一条日志，
  行为回到改造前；需要加密传输时建议用 `mode=ftp` + 隧道级 TLS（`tls_enable`）承载控制通道
- 不再需要在内网 FTP 上手工固定 PASV 端口段，也不必为每个数据端口各建一条隧道

## 客户端最大连接数
为防止恶意大量长连接，影响服务端程序的稳定性，可以在web或客户端配置文件中为每个客户端设置最大连接数。该功能针对`socks5`、`http正向代理`、`域名代理`、`tcp代理`、`udp代理`、`私密代理`生效,使用该功能需要在`nps.conf`中设置`allow_connection_num_limit=true`，默认是关闭的。

## 客户端最大隧道数限制
nps支持对客户端的隧道数量进行限制，该功能默认是关闭的，如需开启，请在`nps.conf`中设置`allow_tunnel_num_limit=true`。
## 端口复用
在一些严格的网络环境中，对端口的个数等限制较大，nps支持强大端口复用功能。将`bridge_port`、 `http_proxy_port`、 `https_proxy_port` 、`web_port`都设置为同一端口，也能正常使用。

- 使用时将需要复用的端口设置为与`bridge_port`一致即可，将自动识别。
- 如需将web管理的端口也复用，需要配置`web_host`也就是一个二级域名以便区分

## 多路复用

nps主要通信默认基于多路复用，无需开启。

多路复用基于TCP滑动窗口原理设计，动态计算延迟以及带宽来算出应该往网络管道中打入的流量。
由于主要通信大多采用TCP协议，并无法探测其实时丢包情况，对于产生丢包重传的情况，采用较大的宽容度，
5分钟的等待时间，超时将会关闭当前隧道连接并重新建立，这将会抛弃当前所有的连接。
在Linux上，可以通过调节内核参数来适应不同应用场景。

对于需求大带宽又有一定的丢包的场景，可以保持默认参数不变，尽可能少抛弃连接
高并发下可根据[Linux系统限制](## Linux系统限制) 调整

对于延迟敏感而又有一定丢包的场景，可以适当调整TCP重传次数
`tcp_syn_retries`, `tcp_retries1`, `tcp_retries2`
高并发同上
nps会在系统主动关闭连接的时候拿到报错，进而重新建立隧道连接

## 环境变量渲染
npc支持环境变量渲染以适应在某些特殊场景下的要求。

**在无配置文件启动模式下：**
设置环境变量
```
export NPC_SERVER_ADDR=1.1.1.1:8024
export NPC_SERVER_VKEY=xxxxx
```
直接执行./npc即可运行

**在配置文件启动模式下：**
```ini
[common]
server_addr={{.NPC_SERVER_ADDR}}
conn_type=tcp
vkey={{.NPC_SERVER_VKEY}}
auto_reconnection=true
[web]
host={{.NPC_WEB_HOST}}
target_addr={{.NPC_WEB_TARGET}}
```
在配置文件中填入相应的环境变量名称，npc将自动进行渲染配置文件替换环境变量

## 健康检查

当客户端以配置文件模式启动时，支持多节点的健康检查。配置示例如下

```ini
[health_check_test1]
health_check_timeout=1
health_check_max_failed=3
health_check_interval=1
health_http_url=/
health_check_type=http
health_check_target=127.0.0.1:8083,127.0.0.1:8082

[health_check_test2]
health_check_timeout=1
health_check_max_failed=3
health_check_interval=1
health_check_type=tcp
health_check_target=127.0.0.1:8083,127.0.0.1:8082
```
**health关键词必须在开头存在**

第一种是http模式，也就是以get的方式请求目标+url，返回状态码为200表示成功

第一种是tcp模式，也就是以tcp的方式与目标建立连接，能成功建立连接表示成功

如果失败次数超过`health_check_max_failed`，nps则会移除该npc下的所有该目标，如果失败后目标重新上线，nps将自动将目标重新加入。

项 | 含义
---|---
health_check_timeout |  健康检查超时时间
health_check_max_failed |  健康检查允许失败次数
health_check_interval |  健康检查间隔
health_check_type |  健康检查类型
health_check_target |  健康检查目标，多个以逗号（,）分隔
health_check_type |  健康检查类型
health_http_url |  健康检查url，仅http模式适用

## 日志输出

日志输出级别

**对于npc：**
```
-log_level=0~7 -log_path=npc.log
```
```
LevelEmergency->0  LevelAlert->1

LevelCritical->2 LevelError->3

LevelWarning->4 LevelNotice->5

LevelInformational->6 LevelDebug->7
```
默认为全输出,级别为0到7

**对于nps：**

在`nps.conf`中设置相关配置即可

## pprof性能分析与调试

可在服务端与客户端配置中开启pprof端口，用于性能分析与调试，注释或留空相应参数为关闭。

默认为关闭状态

## 自定义客户端超时检测断开时间

客户端与服务端间会间隔5s相互发送延迟测量包，这个时间间隔不可修改。
可修改延迟测量包丢包的次数，默认为60也就是5分钟都收不到一个延迟测量回包，则会断开客户端连接。
值得注意的是需要客户端的socket关闭，才会进行重连，也就是当客户端无法收到服务端的fin包时，只有客户端自行关闭socket才行。
也就是假如服务端设置为较低值，而客户端设置较高值，而此时服务端断开连接而客户端无法收到服务端的fin包，客户端也会继续等着直到触发客户端的超时设置。

在`nps.conf`或`npc.conf`中设置`disconnect_timeout`即可，客户端还可附带`-disconnect_timeout=60`参数启动

## 多服务端穿透

同一个内网服务可以同时挂到多个 nps 服务端节点上，客户端会为每个服务端建立**独立的控制通道与隧道**，任何一个节点掉线都不影响其它节点，也不会中断已有的本地监听。

在 `npc.conf` 的 `[common]` 中把 `server_addr` 写成多个地址即可，支持逗号、分号或空格分隔：

```ini
[common]
server_addr=nps-a.example.com:8024,nps-b.example.com:8024
conn_type=tcp
vkey=123
auto_reconnection=true
```

命令行方式同样支持：

```bash
./npc -server=10.0.0.1:8024,10.0.0.2:8024 -vkey=123 -type=tcp
```

行为说明：

- `[common]` 下除 `server_addr` 外的配置，以及所有 host / tunnel 段，会分别注册到每个服务端；同一个 `server_port` 在不同机器上互不影响。
- 每个服务端单独重连（间隔 5 秒），失败日志带 `[服务端地址]` 前缀，便于区分节点。
- `secret` / `p2p` 的本地监听端口（`local_port`）只在客户端启动一次，不会因为节点数量而重复绑定。
- `file` 模式的本地文件服务跟随各自的服务端建立独立隧道。
- 公网模式（服务端返回临时 vkey）下，`npc_vkey.txt` 只记录第一个服务端的 vkey，用于 `npc status` 查询；其余服务端各自使用自己的 vkey 运行，互不覆盖。

## 后台管理界面

管理界面在保留原有功能与语言切换机制的前提下，引入了 Light-Year-Admin-Template v5 的视觉风格，样式集中在 `web/static/css/lightyear.css`，通过覆盖层实现，不改动既有 DOM 结构与脚本：

- 深蓝渐变侧边栏，菜单按「概览 / 客户端与节点 / 穿透管理 / 帮助与支持」分组，当前页高亮为主色胶囊
- 浅灰画布 + 白色圆角卡片 + 柔和阴影，卡片 hover 提升
- 仪表盘 KPI 改为彩色图标卡片（连接端口 / 客户端总数 / 在线客户端 / TCP 连接）
- 表格表头、行 hover、分页、搜索框、按钮统一为主题色
- 输入框聚焦主色描边，登录页与注册页使用浮动标签（标签随聚焦 / 有值上浮，不再只是占位符）

新增分组标题的词条位于 `web/static/page/languages.xml`（`word-group-overview`、`word-group-node`、`word-group-tunnel`、`word-group-support`），需要其它语言时按同样格式补充即可。

## 加密代理与 VPN 隧道

`nps` 只是把内网出口搬到公网端口，不做 VPN 协议栈，公网端口上跑什么由隧道模式决定。

### SOCKS4 / SOCKS4a / SOCKS5 同端口

`socks5` 模式的端口在读取首字节后判断版本：`0x05` 走 SOCKS5 协商，`0x04` 走 SOCKS4/4a。
SOCKS4a 的域名（IP 为 `0.0.0.x` 时跟在 USERID 后面）同样解析，`BIND` 等非 `CONNECT` 命令按协议返回 `0x5b` 拒绝。
隧道配置了用户名密码时只对 SOCKS5 做认证，SOCKS4 没有认证字段，协议本身不支持。

### WireGuard 与 PPTP

- **WireGuard** 只跑 UDP，用 `mode=udp` 隧道把 UDP 端口映射出来即可，`nps` 不解析报文，密钥与 peer 都在 WireGuard 侧配置。
- **PPTP** 的数据面是 GRE（IP 协议 47），既不是 TCP 也不是 UDP，隧道无法承载；需要公网侧机器有真实 IP 并放行 GRE，`nps` 不能中转。

### VPN 服务端部署计划（SOCKS5 / PPTP / L2TP / IPsec / IKEv2 / SSTP）

`server/vpn` 做的是判定与生成，不碰协议栈：它在启动前就算清一个协议能不能走隧道，然后把 accel-pppd / strongSwan 的配置写出来交给成熟实现去跑。这样 PPTP 与 IPsec 能真正跑起来，而不是留一个收不到报文的占位实现。

| 协议 | 数据面 | 承载方式 | 服务端实现 |
| --- | --- | --- | --- |
| `socks5` | SOCKS5 / SOCKS4 / SOCKS4a（TCP） | 一条 `mode=socks5` 隧道，`nps` 自己终结 | nps 内置 |
| `sstp` | PPP over TLS（TCP 443） | 一条 `mode=tcp` 隧道 | accel-pppd |
| `ikev2` | IKE UDP 500 + ESP over UDP 4500 | 两条 `mode=udp` 隧道 | strongSwan |
| `l2tp` | L2TP UDP 1701 + IPsec NAT-T 4500 | 三条 `mode=udp` 隧道 | accel-pppd + strongSwan |
| `pptp` | GRE（IP 协议 47） | 无法透传，`edge-only` | accel-pppd |
| `ipsec` | 原生 ESP（IP 协议 50） | 无法透传，`edge-only` | strongSwan |

- `socks5` 是表里唯一不需要边界机的：`BuildPlan` 只返回一条 `mode=socks5` 隧道与客户端填法，`pool` / `dns` / `psk` 对它无效，也不需要账号文件

- `Protocols()` 返回能力表，`Lookup()` 按名字取，两者都不依赖运行环境，web 与文档共用同一份定义
- `BuildPlan()` 先判定 `transport`：`nps-tunnel` 才生成 `tunnels` 清单，`edge-only` 直接给出 `warnings`，避免用户照着映射出一个收不到 GRE/ESP 的端口
- 地址池按 CIDR 推算网关与池边界（网关取第一个地址，池从第二个地址到广播前一个），`/30` 这种放不下网关加客户端的直接报错
- `accelConf()` 只生成 PPP 层配置（`[pptp]` / `[l2tp]` / `[sstp]` + `[ip-pool]` + `[chap-secrets]`），IPsec 参数一律留给 `swanctlConf()`
- `swanctlConf()` 中 `ikev2` 用 EAP-MSCHAPv2 + `pools`，`ipsec` 用 IKEv1 PSK 并写死 `forceencaps = yes`（没有 NAT-T 时原生 ESP 出不了隧道）
- 接口只返回配置文本与步骤，不写 `/etc`、不启动进程：这些需要 root，放在部署脚本里更安全
- 生成物默认按长期在线调过：`swanctlConf()` 固定写 `mobike`（IKEv2 换网不重连）、`dpd_delay`/`dpd_timeout`（死 SA 不占地址池）、`rekey_time`/`over_time`/`rand_time`（重协商摊开，不集体重协商）；`accelConf()` 固定 `verbose=0`、`thread-count` 随规模调、`single-session=replace`
- 承载方式是 `mode=udp` 的协议，`warnings` 里会说明 nps 侧的空闲会话回收（120 秒）与客户端 NAT-T keepalive 的关系：keepalive 关掉后 SA 建成再静默，映射会被回收

### 后台「VPN 服务」页重建（0.32.0）

0.31.0 的 VPN 页是一个长页面：协议矩阵、生成表单、生成结果从上往下堆，配置项一多就找不到入口，窄屏还会互相挤压。0.32.0 把这一页重做成四块，并补上「账号」与「在线客户端」这两个之前完全缺失的能力：

- `概览`：在线客户端、启用账号/总数、会话上下行四张 KPI，下面是协议承载矩阵与四步引导
- `账号管理`：新增 / 启停 / 改密码 / 删除，可只给某个协议用；密码 8-64 位可打印 ASCII，落盘到 `conf/vpn_accounts.json`（`0600`，先写 `.tmp` 再 rename），列表里只显示长度不显示明文
- `在线客户端`：账号、协议、客户端地址、分配地址、在线时长、会话上下行、速率，5 秒轮询 `/vpn/sessions` 局部刷新，不重绘整页
- `部署计划`：原生成表单 + 结果，留空账号时自动取账号管理里对该协议有效的账号

数据和界面之间的那条线是这样接上的：nps 看不到 PPP/SA 会话（认证与地址分配都在边界机），所以由 accel-ppp 的 `ip-up` / `ip-down` 脚本把会话与流量 POST 回 `/api/v1/vpn/sessions`。`server/vpn/accounting.go` 生成这两个脚本：

- 上线脚本 fork 到后台后立刻退出（accel-ppp 等 `ip-up` 返回才继续建会话，脚本里不能有阻塞调用），之后每 30 秒读 `/sys/class/net/<iface>/statistics/{rx,tx}_bytes` 上报一次
- 下线脚本报一次 `closed`，nps 把这段流量并进账号的历史累计
- 上报按 `user + client_ip`（或脚本给的 key）归并同一会话；`closed` 与超时清理都会把流量结算一次，重复 `closed` 不会重复累加
- 3 分钟没有上报按离线处理，避免一次网络抖动就把在线客户端算掉线

`server/vpn/store.go` 负责这两份状态：账号表落盘（`conf/vpn_accounts.json`），会话表只在内存。速率用相邻两次上报的差值算，脚本 30 秒报一次就得到 30 秒平均速率，不会因为页面刷新频率跳动。

界面实测（`web_port=18092`，Playwright 逐页截图核对）：

- 概览：四个 tab、四张 KPI、协议矩阵（PPTP/IPsec 标 `仅边界机终结`，其余标 `可走隧道`）与四步引导对齐正常
- 账号管理：新增 `alice` 后 `conf/vpn_accounts.json` 出现该账号；重名返回「账号 alice 已经存在」、短密码返回「密码长度需要在 8-64 之间」；停用/启用、改密码都落到 json
- 在线客户端：上报两条会话（`sstp` 与 `ikev2`）后页面显示 2 个在线、`2.50MB / 9MB`，表格两行数据齐全；`closed` 上报后掉到 0，账号累计变成 `1MB / 4MB`
- 部署计划：SSTP 生成 `tcp 443` 隧道一条、`accel-ppp.conf`（含 `ip-up` / `ip-down` 指向上报脚本）与两个上报脚本，步骤里包含证书 SAN、SNAT 与「填对 NPS_API / NPS_KEY」

修掉的两个界面问题（都是实测截图才发现的）：

- 写操作的方法名（`AccountSave` 等）不是模板名，`s.display()` 会去找 `vpn/accountsave.html` 并抛 `template Execute err`，现在显式传 `s.display("vpn/accounts")`
- `hidden` 类在 Bootstrap 4 里已经不存在，弹窗提示文本被直接渲染在页面底部；改成行内 `style="display:none"`

### 后台「VPN 服务」页（0.31.0）

0.30.0 只把这个能力做成了 `/api/v1/vpn/plan`，后台里一行入口都没有，用起来会以为 nps 根本没有 VPN 功能。0.31.0 加了一个页面（`穿透管理 → VPN 服务`，`web/controllers/vpn.go` + `web/views/vpn/index.html`）：

- 左栏是生成表单：协议、客户端连接地址、内网服务端地址、地址池、DNS、证书 CN/SAN、PSK、VPN 账号（一行一个 `用户名:密码`）
- 右栏是协议矩阵：每种协议的承载方式（可走隧道 / 仅边界机终结）、要放行的端口，以及 GRE/ESP、NAT-T 这类容易踩的限制说明
- 提交后在同页给出隧道清单、配置文本、操作步骤、注意事项与客户端填写参数，配置可一键复制
- 可透传的协议（SSTP / IKEv2 / L2TP）每条隧道后面有「新建隧道」按钮，跳到 `/index/add?type=…&port=…&target=…&remark=…`，`IndexController.Add()` 会把 `port` / `target` 预填进表单，不用手抄
- PPTP 与 IPsec 不会给出隧道清单，只给配置与边界机部署步骤，并明确写出「硬映射端口只会得到一个收不到包的端口」
- 页面和接口行为一致：只生成文本，不写 `/etc`、不启进程；含账号与 PSK，因此只对管理员开放（子账号访问得到 403 页）
- 回填时只恢复 `public_host` / `target` / `pool` / `dns` / `cert_cn`，密码与 PSK 不回写进 HTML，避免明文留在页面源码里

页面实测（`web_port=18091`，登录后提交 SSTP 与 IKEv2）：

- SSTP：隧道清单一条 `tcp 443 → 10.0.0.1:443`，`/etc/accel-ppp.conf` 含 `[sstp]`、`[ip-pool] 192.168.50.x`、`[chap-secrets] alice=*Pass1234`，步骤里带证书 SAN 与 SNAT 命令
- IKEv2：两条 `udp` 隧道（500、4500），`swanctl.conf` 正常生成，新建链接分别指向 `port=500` 与 `port=4500`
- PPTP / IPsec：无隧道清单、无新建链接，分别打印 `edge-only` 与「数据面不是 TCP/UDP」的说明
- 校验分支：`ipsec` 不给 `psk` 返回「ipsec requires psk」；`pptp` 不给账号返回「at least one vpn user is required」

### 空闲连接被误杀（长连稳定性，0.30.0 已修）

真正的元凶不在 UDP 层，而在 `lib/goroutine/pool.go` 的 `keepAliveTail`：它每 5 秒检查最近一次写入时间，连续 `closeLingerAfterEOF`（5 秒）没有流量就关闭两端。本意是「一端已经 EOF、响应也发完了，别让连接继续占 fd」，但实现里没有判断「是否已经有一端结束」，于是**任何**安静 5 秒的连接都会被掐断：

- UDP 隧道：会话建立后 7 秒左右读循环收到 EOF，会话被销毁，下一包重建映射。对 IKEv2/L2TP 的 NAT-T 通道影响最直接——SA 建成后数据面可能长时间没有业务报文，映射一拆，客户端下次发包从新端口进来，只有 MOBIKE 能救回来，否则整条重连
- TCP 隧道：SSH、RDP、数据库连接、WebSocket 这类空闲超过 5 秒的长连接同样被断开（实测空闲 10 秒后第二轮收发超时）

现在的处理：

- `connGroup` 增加 `finished` 计数，`copyConnGroup` 结束时自增；`keepAliveTail` 只在 `finished > 0`（某个方向已结束）时才按空闲收尾，两个方向都活跃时安静不算结束
- `server/proxy/udp.go` 同步去掉下行读超时：底层 mux 的超时错误与 `io.EOF` 无法区分，留着超时就会把安静的会话当失效；会话是否过期统一交给 sweeper 按 `udpSessionIdleTimeout`（120 秒）判定，它关掉 target 后读循环立即退出，不会泄漏
- 每包一个 goroutine，用 `udpMaxInflight`（1024）信号量限流：处理不过来直接丢包（UDP 语义允许），避免流量突增时 goroutine 与缓冲区无限堆积

判定实验（同一条隧道复用同一 source port，模拟真实客户端）：

- 修复前：`New udp connection` 出现在发包时，7 秒后就打印 `udp session closed ... err EOF`，静默 65 秒后第二包又建一次会话；TCP 侧空闲 10 秒后 `closed by peer`，第二轮超时
- 修复后：整轮 65 秒静默期间只有一次 `New udp connection`，第二包复用同一会话；TCP 侧空闲 10 秒后仍正常收发
- 空闲会话仍会被回收：静默 200 秒（> 120 秒阈值，且跨过一轮 sweeper 扫描）后第二包重新建立会话并正常收发，说明映射不会无限期占着连接槽

```bash
# 生成的 swanctl 片段（ikev2）
curl -s -X POST http://127.0.0.1:8080/api/v1/vpn/plan \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"protocol":"ikev2","public_host":"vpn.example.com","target":"192.168.1.10",
       "users":[{"name":"alice","password":"s3cret"}]}'
```

## 后台鉴权的默认值陷阱（0.29.0 已修）

0.29.0 之前，后台鉴权有几条路是「配置留空 / 用默认值」就能走通的，公开资料里也有对应的复现方式：

```text
路径一（auth_key 留空）
GET  /auth/gettime                      -> 拿到服务端时间 ts
POST /client/list?auth_key=md5(ts)&timestamp=ts
                                        -> Prepare 里 md5(""+ts) 与参数相等，直接当成管理员

路径二（auth_crypt_key 还是默认值）
POST /auth/getauthkey                   -> 返回 hex(AES-CBC(auth_key, IV=key))
                                        默认 key 公开在 conf 与文档里，解出 auth_key
POST /client/list?auth_key=md5(auth_key+ts)&timestamp=ts
                                        -> 同上，并且能读到所有客户端的 VerifyKey
```

修法：

- `verifyAuthKey()`（`web/controllers/base.go`）：`auth_key` 为空时直接返回 false，不再退化成 `md5(timestamp)`；时间窗 20 秒；比对改用 `subtle.ConstantTimeCompare`。
- `AuthController.GetAuthKey()`（`web/controllers/auth.go`）：`auth_key` 未配置不返回任何东西；`auth_crypt_key` 必须是 16 位且不在弱口令表里；来源必须在 `auth_ip` 内（留空只允许回环）；密文改用随机 IV，并在响应里带 `iv` 字段。
- `crypt.AesEncrypt`：IV 固定等于密钥（等价 ECB）的那个函数标记为 Deprecated，新增 `AesEncryptRandomIV` / `AesDecryptWithIV`；`PKCS5UnPadding` 补上逐字节校验与越界判断，`cbcDecrypt` 挡住不是块大小整数倍的输入（`CryptBlocks` 遇到这种输入会 panic）。
- `public_vkey`：少于 8 位或命中弱口令表（`123`、`12345678`、`test` 等）时启动即禁用该模式并打错误日志，而不是带着弱口令继续跑；vkey 的 md5 比对改为常量时间。

## 域名代理端口被占用导致进程退出（0.29.1 已修）

同机跑 nginx 时两边默认都要 80/443。nginx 先起来后 nps 抢不到端口，
`server/proxy/http.go` 在 goroutine 里打一行错误就 `os.Exit(0)`，整个进程连同 web 管理一起消失
（退出码 0，systemd 还认为它正常退出，所以不会重启）：

```text
[E] listen tcp 0.0.0.0:80: bind: address already in use
```

修法：

- `http.go` 的 `Start()` 改成同步取 listener：端口不可用只跳过这一项并打印可操作日志
  （换端口，或留空交给 nginx 反代 `web_port`），http 与 https 都起不来才返回错误；
- `server.go` 的 `AddTask()` 在打错误日志前对 `t.Client` 判空——域名代理与 web 管理任务没有 Client，
  原来这条路径会空指针 panic，把进程真正打死；
- `tcp.go` 的 `WebServer.Start()` 在 web 端口不可用时给出同样的定位信息，不再只说
  "Web management startup failure"。

复现与复验（`http_proxy_ip` 指向一个不属于本机的地址即可稳定触发 bind 失败）：

```bash
http_proxy_ip=10.255.255.254 http_proxy_port=18081 web_port=18083 ./nps
# 0.29.0：进程退出，18083 连不上
# 0.29.1：进程存活，18083 后台返回 200，日志说明域名代理已关闭以及怎么改
```

同机有 nginx 时请把 `http_proxy_port`、`https_proxy_port` 留空，由 nginx 反代 `web_port`，
详见 `README_zh.md`「与 Nginx 共存」。

## 升级后页面显示 Missing language string（0.32.1 已修）

升级后打开后台，部分文字会原样显示成报错串，例如：

```text
Missing language string "word-vpnonline"
Missing language string "page-listftp"
```

两个独立原因：

- **静态文件被浏览器缓存**。beego 的 `/static/*` 响应没有 `Cache-Control`，浏览器按启发式规则
  自定有效期，升级后仍用旧的 `languages.xml`，新增词条自然取不到。
- **`page-listftp` 这类 key 从来没定义过**。`views/index/list.html` 的标题是脚本拼出来的：

  ```js
  $('#langtag').attr('langtag','page-list' + name.replace(/:.*/,""))
  ```

  `name` 来自控制器的 `SetInfo`，FTP 隧道页是 `ftp`、域名解析页是 `host`，但
  `languages.xml` 里只有 `page-listtcp` / `page-listudp` / `page-listhttpproxy` 等，
  漏了 `page-listftp` 与 `page-listhost`。

修法：

- `web/routers/router.go`：给 `/static/` 加 `Cache-Control: no-cache`。过滤器必须挂在
  `beego.BeforeStatic` 上——beego 在 `BeforeRouter` 之前就把静态文件交给 `serverStaticRouter`
  处理了，挂在 `BeforeRouter` 上对静态文件完全不执行（这一点已用响应头实测确认）。
- `web/static/js/language.js`：请求 `languages.xml` 时带 `cache: false`，jQuery 会加时间戳。
- `languages.xml`：补 `page-listftp`、`page-listhost`。
- `web/controllers/langtag_test.go`：静态校验模版里的 `langtag` 都已在 xml 里定义；
  另按 `IndexController` 中渲染 `index/list` 的 `SetInfo` 反推 `page-list<name>`，
  这类运行期拼出来的 key 也能被测试抓到。

验证（真实进程 + 浏览器）：

```text
GET /static/page/languages.xml  -> Cache-Control: no-cache
/index/ftp                      -> FTP 隧道列表   （原来 Missing language string "page-listftp"）
/index/host                     -> 域名解析列表   （原来 Missing language string "page-listhost"）
/vpn/index、/vpn/clients        -> 中英文均无 Missing
```

## AI 反向代理：OpenAI 接口 + Gemini 上游（0.33.0）

nps 现在可以把 Gemini 包装成 OpenAI 兼容接口，客户端只改 `base_url` 就能接入
（Cursor、Cherry Studio、Continue、脚本里的 openai SDK 都是这套协议）。

配置（`nps.conf`，`ai_proxy_port` 留空即关闭）：

```ini
ai_proxy_port=8081
ai_proxy_upstream=https://generativelanguage.googleapis.com
ai_proxy_key=AIza...
ai_proxy_token=sk-nps-xxxx
ai_proxy_allow_ip=127.0.0.1,192.168.0.0/16
ai_proxy_model=gemini-2.5-flash
#ai_proxy_model_map=gpt-4o=gemini-2.5-pro
```

同一个端口两组入口：

| 入口 | 用途 |
| --- | --- |
| `/v1/chat/completions` | OpenAI 对话接口，翻译成 Gemini `generateContent`，支持 `stream` 与 `tools` |
| `/v1/models` | 模型列表，上游不可用时回退内置别名表 |
| `/v1beta/*` | 原样反代到上游，给官方 Gemini SDK 用 |
| `/healthz` | 存活检查，不需要鉴权 |

实现要点：

- `server/aiproxy/convert.go`：OpenAI ↔ Gemini 的双向翻译。`system` / `developer` 折进
  `systemInstruction`；连续同角色的消息合并成一轮（Gemini 不接受同角色连续出现）；
  `tool` 消息只有 `tool_call_id`，函数名从上一轮 `tool_calls` 里回查后填进 `functionResponse`；
  函数的 JSON Schema 会剔掉 `$schema` / `additionalProperties` 这类 Gemini 不认的关键字。
- `server/aiproxy/proxy.go`：流式把 Gemini 的 SSE 逐块改写成 OpenAI 的 `chat.completion.chunk`，
  首块补 `role`、末块补 `finish_reason`、然后发 `data: [DONE]`；单块解析失败只丢这一块，
  不终止整条流。响应头带 `X-Accel-Buffering: no`，避免 nginx 把流攒成一整块。
- 模型名：`gemini-*` 原样透传，`provider/model` 形式取最后一段，`gpt-4o` / `claude-3-5-sonnet`
  等内置别名映射到 Gemini，认不出的名字落到 `ai_proxy_model`（客户端把模型名写死在配置里，
  直接返 404 反而没人改得动）。
- 鉴权：`ai_proxy_token` 与上游 key 共用 `Authorization` 头，因此只配 token 不配 key 会在
  启动时被拒绝并说明原因；`ai_proxy_allow_ip` 支持 IP / CIDR / 前缀通配，
  两个都不配等于任何人都能白用上游 key。

后台「AI 反代」页展示监听地址、上游、上游 key 是否配置、令牌是否开启，
以及请求总数 / 失败 / 进行中 / 输入输出 token 和每条请求的来源 IP、接口、模型、
状态、耗时（5 秒轮询）。`GET /api/v1/ai/status` 返回同一份数据。

端口绑不上只打一行日志并跳过，nps 的 web 与隧道照常工作——这条规则和 0.29.1 修掉的
域名代理端口冲突行为保持一致。

### 0.33.1：`/v1beta/*` 漏掉的鉴权

`handlePassthrough` 原本只在「没配 `ai_proxy_key` 或没配 `ai_proxy_token`」时才调用
`authorize`，条件写反的直接后果是：**两者都配好之后，`/v1beta/*` 完全不校验令牌与来源**。
拿着一个随便编的 `Authorization: Bearer WRONG` 请求
`/v1beta/models/<model>:generateContent`，会拿到 `200` 以及上游的真实响应，代价记在这台
服务器的 `ai_proxy_key` 上——等于把收费额度挂在公网上。

修复：透传路径无条件走 `authorize`（来源白名单 + 常量时间令牌比对），与
`/v1/chat/completions` 一致；同时给 `authorize` 补上 `?key=` 兜底，让「不配
`ai_proxy_key`、由客户端自带 Gemini key」的模式在原生 SDK / curl 示例下也能用。
`TestPassthroughRequiresAuth` 锁定 key 与 token 同时存在时的三种令牌场景与来源拒绝，
`TestPassthroughQueryKey` 锁定 `?key=` 透传。

### 0.35.0：VPN 部署页简化成三步

0.32.0 的部署页把 10 个字段平铺在一张表单里：协议、公网地址、内网服务端地址、地址池、
DNS、证书名、PSK、账号、上报地址、上报密钥。用过 nps 的人知道后 8 项基本不用碰，第一次
打开的人则不知道哪几项必须填，只能全部试一遍。

改动：

- **表单拆两级**：上面只留「① 选协议 / ② 客户端要连的地址 / ③ 拨号账号」，其余收进
  `<details>` 的「高级选项」，默认折叠；地址池与 DNS 已带默认值（`192.168.100.0/24`、
  `1.1.1.1,8.8.8.8`），不动也能生成计划。
- **协议从下拉框改成卡片**：每个协议带一句话适用场景（`Protocol.Scene`），SSTP 标「推荐」
  （`Protocol.Recommended`）。原来只有标题加后端名，不懂协议的人无从判断该选哪个。
- **上报地址与密钥自动填**：地址取当前访问后台的 Host，密钥取 `nps.conf` 的 `api_key`，
  直接写进生成的 `nps-vpn-up.sh` / `nps-vpn-down.sh`。原先是「落盘后要做的一件事」，漏了
  就 401、在线数永远是 0。页面上填了就用填的（`report_source=form`）；没填则回退到
  `api_key`（`report_source=config`）；两边都没有才留占位值并给提示（`report_source=none`）。
  生成物含明文 key 时，结果区会提示别把这一页截图外发。
- **错误提示改成能照着做的话**：没有账号时不再抛 `at least one vpn user is required`，而是
  「先到「账号管理」加一个拨号账号（密码至少 8 位），再回来生成计划」。
- **概览页四步引导带状态**：有账号时第 1 步打勾，`api_key` 已配时第 4 步打勾，否则给
  「去设置」链接。

`BuildPlan` 的步骤文本也跟着变：上报参数齐全时那一步是「已写进脚本，只需确认边界机能访问
<地址>」，不齐全时才是原来那句「把 NPS_API / NPS_KEY 改成实际地址与密钥」。

API 行为不变：`/api/v1/vpn/plan` 仍按传入参数生成，`report_key` 为空时由服务端补 `api_key`。
`/api/v1/vpn/protocols` 的响应多了 `scene` 与 `recommended` 两个字段，属于纯增量。

### 0.36.0：VPN 改由服务端直接提供

用户反馈「vpn 是让服务端提供的，不是客户端要创建 vpn」。这句话说清了 0.30～0.35 的方向错了：
那些版本把 VPN 做成「给内网 VPN 服务端开一条隧道」，于是管理员必须先到「新建隧道」页
一条条填端口和目标，还得手填客户端 ID。VPN 本来就是服务端该给的能力，让用户搬运端口
等于把实现细节推给了用户。

改动分两层。

**第一层：nps 直接在服务端监听（`server/vpn/relay.go`、`service_store.go`）**

- `RelayService` / `RelayPort` 落盘到 `conf/vpn_services.json`，页面上的开关只做两件事：
  改配置 + `Relay().Start()`；`Start` 失败会回滚配置，不会出现「页面显示已启用、实际没监听」。
- 数据面：TCP 用 `io.Copy` 双向直通（SSTP 是长连接，不能靠超时收尾）；UDP 按客户端地址
  建会话，回包写回原地址，静默 120 秒由 sweeper 连 socket 一起回收。
- 目标端口默认「公网端口 + 10000」（`DefaultTarget`）：nps 占 443，accel-pppd 就别再抢 443。
  页面可以按 `端口=目标` 一行一个改，也允许换成非标准端口（443 常被 nginx 占着）。
- `CanRelay` 要求数据面全部是 TCP/UDP：PPTP 有控制端口 1723 但数据面 GRE 没有端口，
  只判断「有没有端口」会误判成可中继，所以逐个端口检查 `Port > 0`。
  PPTP 与原生 IPsec 因此不给启用按钮，`Save` 直接拒绝并说明要装在边界机上。
- 启动时 `Restore()` 把上次启用的入口重新拉起来；单个端口绑不上只打一行日志，
  不能因为一个 VPN 入口让整个后台起不来。

**第二层：隧道那条路保留，但不再是主路径**

`index/add` 的客户端字段改成下拉（`clientSelectOptions`，显示 `ID · 备注`），
`tunnelAddURL` 补 `client_id`；部署页多了「生成并创建隧道」（`do=create`，幂等：
同类型同端口已存在就跳过，`AddTask` 失败会把刚写进 `tasks.json` 的那条删掉）。
这条路径用于「VPN 守护进程在另一台内网机器上」，由 npc 落地。

管理页新增「服务端 VPN」标签页（`views/vpn/services.html`），列出六个协议、
默认端口、是否在监听、连接数与上下行累计，以及每个协议一句适用场景。

验证：单元测试用真实 socket 覆盖 TCP 双向转发、UDP 会话复用与回包、`CanRelay` 对
GRE/ESP 的拒绝、服务表启用/停用/重载、PPTP/IPsec 被拒；进程级验证启用 SSTP（18443
→ 127.0.0.1:28443），本机 echo 对端收到并回显，停用后端口关闭，重启后自动恢复监听。

顺带在 README 里补了「能不能用 Gemini 账号登录而不是 API Key」：不支持，只认 API Key，
原因与替代做法（外部 OAuth 适配层指向 `ai_proxy_upstream`）写在 AI 反代章节。

### 0.36.1：服务端直通的三处硬伤

0.36.0 的直通层写完只测了 echo 对端，换成真实 TLS 一跑就露出三个问题。

**一、TCP 半关把回包截掉（`server/vpn/relay.go`）**

`pipeTCP` 原来是「任一方向 `io.Copy` 返回就 `return`」，两个 `defer Close()` 立刻把两条连接
关掉。PPP 断开时客户端先半关写方向，守护进程还在关闭握手里回最后一段——这段会被截掉。
现在一个方向结束后先 `CloseWrite` 对端（把半关传播过去），再等另一个方向收尾，最多等
`relayDrainTimeout`（30 秒）。

改之前先写了用例 `TestRelayTCPHalfCloseDrain`：客户端写一段、`CloseWrite`，后端读完 EOF 回
`bye`。旧代码读到的是 `EOF`（回包丢了），改完读到 `bye`。这不是推理出来的，是先红后绿跑出来的。

**二、公网端口被扫没有上限**

每条 TCP 会开一对 goroutine 加两块 32KB 缓冲。加了 `relayMaxTCPConns`（默认 2048，所有入口合计），
超限的连接先 `SetLinger(0)` 再关——客户端立刻拿到 RST，而不是「拨号成功、一条数据不回」。
被扫时日志每 100 条记一行，不会把磁盘写满。用例 `TestRelayTCPConnectionLimit` 把上限调到 1 验证。

**三、443 被 nps 自己的域名代理占着，页面却显示「已启用」**

这是进程级验证时撞出来的：默认 `nps.conf` 里 `https_proxy_port=443`，VPN 入口也要 443，
Windows 上两边都能 bind 成功，流量全被 https 代理接走，客户端握手直接卡住。

现在 `Save` / `Restore` 先跑 `checkOwnPorts`：`web_port`、`http_proxy_port`、`https_proxy_port`、
`bridge_port`、`p2p_port`（含 +1/+2）任一命中就拒绝，并说明是哪一个配置项占的、该怎么办。
用例 `TestServiceStoreRejectsOwnPort` 覆盖；进程级验证里把 `https_proxy_port=443` 打开后，
日志变成 `cannot start ... https_proxy_port`，且不再出现 `vpn service sstp listening`。

顺带修了 `conf/vpn_services.json` 带 UTF-8 BOM 时整表被丢掉的问题（记事本改过的文件就会这样），
现在会先剥 BOM 再解析。用例 `TestServiceStoreReadsBOM`。

另外补了 keepalive（`net.Dialer{KeepAlive: 30s}`）与「目标不可达」的可操作日志：
守护进程没起时日志直接问「accel-pppd / strongSwan 是否在该端口监听」。

**验证**：新增 `TestRelayTLSPassthrough` 用真实 `crypto/tls` 跑——客户端拿到的证书必须来自后端、
安静 6 秒后同一连接还能收发、10 条并发 TLS 会话不串流。进程级用 `.codels/relay-tls-e2e.ps1`
跑真实 `nps.exe` + `openssl s_server`：恢复监听、443→10443 TLS 透传、curl 用后端证书校验通过、
空闲 25 秒后再连仍可用、端口冲突被拦下，7 项全过。

### 0.36.2：多端口协议点「启用」必失败

**现象**：在「服务端 VPN」页点 IKEv2 或 L2TP 的「启用」，一定报

```text
invalid target "127.0.0.1:105004500=127.0.0.1:14500": too many colons in address
```

**根因**：`serviceRow` 把多个端口拼成 `port=target` 换行串，塞进模板里**单个** `<input type="text">`。
浏览器的单行 input 会把换行吃掉，两行粘成
`500=127.0.0.1:105004500=127.0.0.1:14500`；旧解析按第一个 `=` 切开，
端口取 500、目标取剩下的一整串，于是 `net.SplitHostPort` 报 too many colons。
单端口协议（SSTP / SOCKS5）只有一行，所以从没暴露过。

**改法**：

- 模板改成每个端口一行，左右两列分别是「公网端口」和「转发目标」，都以同名多值提交
  （`port` / `target`），不再有字符串拼接。
- `parseRelayPorts` 改成按列读，逐条校验：端口必须是 1-65535、同一端口不能填两次、
  目标必须能通过 `net.SplitHostPort`（错误里指名是哪个端口、该长什么样）。
- 旧版单串输入仍然接受（只有一行、只有一个 `=` 时才走兼容分支）；出现多个 `=` 直接给
  中文提示「请每个端口单独一行」，而不是拼出非法地址再让底层报英文。
- 端口绑定失败的提示从 `listen tcp/443: ...` 改成
  「sstp 的端口 443 监听失败（…）：可能已被其它程序占用，改成别的端口再试」。
- 端口被 nps 自己占着时，提示补上可直接采用的替代端口：
  「① 把端口改成 1443（客户端就连 你的域名:1443）；② 把 https_proxy_port 留空并重启 nps」。

**验证**：进程级在真实 `nps.exe` 上复现原报错（与用户反馈逐字一致），改后同一操作
`ikev2 listening, 2 port(s)`、`vpn_services.json` 落两个正确目标、500/4500 两个 UDP 端口都在监听；
SSTP 单端口同样正常。新增 8 个用例覆盖多端口解析、粘串拒绝、单串兼容、默认值、
非法目标、非数字端口、重复端口。`https_proxy_port=443` 时恢复被拦并给出替代端口 1443。

### 0.36.3：侧边栏跟着页面滚走、菜单入口被挤出可视区、窄屏抽屉打不开

**现象**（三条都是布局，跟功能无关）：

1. 页面比屏幕长时往下滚，整个左侧深色栏跟着上移，滚动越多左边露出越多空白画布。
   实测 1440×900 的设置页滚 60px，侧栏 `top` 从 0 变成 -60。
2. 菜单加到 13 个入口后总高 985px。1280×720 下「VPN 服务」「AI 反代」「鉴权与 API」
   「使用说明」全部在可视区之外，只有一条 6px、透明度 .18 的滚动条提示还能往下滚——
   看起来就像入口不见了。
3. 视口窄于 768px 时侧栏被收成 0 宽、正文却仍留出 70px 空列；点汉堡后只滑出 70px 的纯图标条，
   文字永远不出现，手机上等于没法导航。

**根因**：`#wrapper` 是 flex 容器，`nav.navbar-static-side` 是普通 flex 子项，只有 `height: 100vh`
而没有 `position`，所以它随文档一起滚动，高度也只到一屏；`body` 上没有 `fixed-sidebar` 类，
inspinia 为「固定侧栏」和「窄屏抽屉」准备的那批规则全都没命中（`body.fixed-sidebar.mini-navbar`
之类）。菜单则纯粹是条目变多后超出 768/720 高度。

**改法**（只动 CSS 与一处模板，不动结构与脚本）：

- 侧栏改 `position: fixed; top: 0; height: 100vh`；它退出 flex 流后，正文在
  「侧栏收起态适配」里统一用 `margin-left` + `width: calc(100% - 列宽)` 让位：
  展开 220px、收起 70px、窄屏 0。
- 压缩行距把菜单整体高度从 985px 降到 760px：链接 `padding` 10→7、`margin` 2→1，
  分组标题上边距 16→8、下内边距 6→4，头部 22/18/14→14/16/10，底部留白 16→8。
  1366×768 与 1440×900 下不再出现菜单内部滚动条；1280×720 只剩底部装饰行需要 48px 滚动，
  13 个入口全部在一屏内。
- 去掉只有一项的「概览」分组标题（仪表盘本身就在最上面），少一个层级标签。
- 滚动条加宽到 8px、透明度提到 .3，小屏需要滚的时候看得出来。
- 窄屏补一套抽屉规则：`body.body-small` 下侧栏固定 220px 宽、`translateX(-220px)` 移出视口，
  正文铺满整宽；点汉堡（`mini-navbar`）滑入，并把 `style.css` 在 `mini-navbar` 下隐藏的
  文字、分组标题、头像重新显示出来。
- 顺手修掉两个跟着一起暴露的空页面：
  - `IndexController.Edit` 在隧道不存在时调用 `s.error()` 之后仍继续执行 `display()`，
    把错误页覆盖成一份没有 `.t` 的编辑页，模板在 `eq false .t.TlsEnable` 处直接报
    `invalid type for comparison`，浏览器拿到的是空白页。改为 `s.error()` 后 `return`。
  - `BaseController.error()` 没给 `.menu` 默认值，而 `layout.html` 每个菜单项都在
    `eq "index" .menu`，于是任何走错误页的请求（如 `/index/edit?id=999`）同样是空白页。
    补成与 `display()` 一致的默认值。
- 新建 / 编辑隧道页原来在侧栏没有选中项（`.menu` 落到 `add` / `edit`），
  现在按隧道类型折成列表页 key（`httpProxy` → `http`），新增 `tunnelMenuName` 与单测。

**验证**：Playwright + 真实 `nps.exe`，四种视口逐项测量。

- 1440×900 / 1366×768 / 1280×720：侧栏 `position: fixed`，滚到 400px、页面底部时 `top` 恒为 0；
  正文 `left` = 侧栏右边 220（收起态 70），缝隙 0，横向溢出 0。
- 1366×768 菜单 768/768 不出滚动条；1280×720 只剩「NPS」装饰行需滚 48px，
  VPN 服务 552-587、AI 反代 587-623 均在首屏。
- 600×900：关闭时侧栏 `left=-220`（在视口外），正文 0→600 铺满；点汉堡后 `left=0`、
  文字与分组标题可见、点「VPN 服务」正常跳到 `/vpn/index`，跳转后抽屉自动收起。
- 收起态 70px、再展开回 220px，两次切换都没有缝隙与横向滚动。
- 13 个页面（仪表盘 / 客户端 / 各隧道列表 / VPN 四个页 / AI / 设置）全部 `200`，
  `Missing language string` 计数 0，横向溢出 0，侧栏选中项与当前页一致。
- `/index/edit?id=1` 渲染出表单且选中「HTTP 代理」；`/index/edit?id=999` 变成正常错误页
  （265 字符，不再是空白），日志里不再出现 `invalid type for comparison`；
  新建页 `?type=tcp` / `?type=udp` / 不带参数分别选中 TCP、UDP、TCP。
- `node .codels/check-html.mjs` → `ALL_TEMPLATES_BALANCED`；`go build` / `go vet` / `go test` 见提交前记录。

### 0.36.4：VPN 客户端报「尝试的 VPN 隧道失败」

现场：在服务端启用 SSTP（443 → 127.0.0.1:10443）后，Windows 客户端拨号一律失败，
提示「尝试的 VPN 隧道失败」，日志里没有任何可用信息。查出两个各自独立的原因，
第二个还说明「服务端直通」这条路对多数协议根本不成立。

**一、生成的 accel-ppp 配置从来没有 bind（`server/vpn/accel.go`）**

`accelConf` 只写 `[sstp]` / `[pptp]` / `[l2tp]` 段与证书、地址池，**没有任何监听地址**，
accel-pppd 于是按自己的默认端口去听——SSTP 443、PPTP 1723、L2TP 1701。
而服务端直通让 nps 占住公网 443，把流量转到 `127.0.0.1:10443`，那里没有任何进程应答，
连接被直接拒绝。客户端拿不到 TLS 层错误，只说隧道失败。

现在 `accelConf` 多一个 `bind` 参数，并在段内写成 `bind=<addr>`；值由 `bindForTarget`
从目标地址推出：目标在回环（127.0.0.1 / localhost / ::1）才写，说明守护进程与 nps 同机、
必须正好听在中继的转发地址上；目标是内网另一台机器时不写，否则那台机器会只接受本机连接。
SSTP 计划里还会追加一条 warning，写明「公网 443 归 nps、守护进程听 10443、客户端仍然连 443」。

**二、`CanRelay` 放过了三个中继不了的协议（`server/vpn/relay.go`）**

原来只判「数据面端口是否为 0」，于是 IKEv2、L2TP、SOCKS5 都显示成可启用：

- IPsec / IKEv2 / L2TP：客户端固定连 UDP 500/4500，中继会把源地址改写成 127.0.0.1，
  而且 500 与 4500 各自是一条独立的中继 socket，charon 看到的是两个不同对端，
  协商进行到一半就断——客户端同样只说「VPN 隧道失败」；
- SOCKS5：那是 npc 侧的隧道 mode，服务端根本没有对应监听，转了也是转到空气。

`CanRelay` 现在只对 SSTP 返回 true，其余走 `relayBlockReason`，逐协议给出能照做的一句话
（比如 PPTP 要放行协议 47、IKEv2 要让 strongSwan 直接监听公网 500/4500）。
页面据此按协议显示 `info-vpnedge<protocol>` 词条，不再统一显示「GRE / ESP 转不了」——
那句话对 IKEv2 是错的，只会把人带偏。

**验证**：`TestAccelConfWritesBind`（写 bind / 空 bind 不写）、`TestBindForTarget`（回环与内网地址）、
`TestBuildPlanSSTPBindsLocalRelay`（计划里确实带 bind），`TestCanRelay` 改为锁定
「只有 sstp 可中继」并要求其余协议必须给出原因。`go build` / `go vet` / `go test` 见提交前记录。
未验证：真实 accel-pppd 落盘后是否接受 `bind=` 这一行（不同发行版打包的 1.12/1.13 都支持，
但本机没有 Linux 边界机可测）；真实 Windows SSTP 客户端拨号。

### 0.36.5：升级后 IKEv2 的 UDP 500 反复报「已被占用」

现场：升级到 0.36.4 后，日志里每次启动都有

```text
[E] vpn services: cannot restore ikev2: ikev2 的端口 500 监听失败（listen udp :500: bind: address already in use）
```

而页面上 IKEv2 那行明明已经不给开关了。

原因是 `Restore()` 只校验了「与自己端口冲突」，没有校验「这个协议到底能不能中继」。
0.36.0 时 IKEv2 还能点启用，`conf/vpn_services.json` 里留着 `enabled=true`；升级后启动时
`Restore()` 照旧去 `Relay().Start()`，于是去抢 UDP 500——而 500 通常已经被本机的 IKE 服务占着
（Linux 的 strongSwan charon、Windows 自带的 IKEEXT），表现为反复 bind 失败，
配置却一直停在「已启用」。

修法两处：

- `Restore()` 遇到 `!CanRelay(p)` 的协议直接跳过，**并把该条目的 `Enabled` 落成 false**（连同协议表里
  已经不存在的项一起清掉）。不写回磁盘的话，下次启动会再报一遍同样的错。
- `listenFailHint()` 按端口性质给话：500/4500（IKE）与 1723（PPTP）是协议写死的端口，
  不再说「改成别的端口再试」——那是错的方向，改了客户端就连不上——而是说清「本机已有 IKE 服务在跑，
  该由 strongSwan 自己绑这两个端口」，并附上当前系统的查占用命令（`ss -lnup | grep :500` /
  `netstat -ano -p udp | findstr :500`）。

**验证**：`TestRestoreDisablesUnrelayable`（配置里放 ikev2 `enabled=true` + 一个 sstp，Restore 后
ikev2 变 disabled、状态落盘、sstp 仍在监听）、`TestListenFailHintFixedPorts`（500 的提示不再出现
「改成别的端口」，其它端口仍然这么提示）、`TestServiceStoreRejectsEdgeOnly` 扩到全部五个不可中继协议。

进程级：`conf/vpn_services.json` 预置 `ikev2 enabled=true` 后启动真实 `nps.exe`，日志为
`ikev2 cannot be relayed by nps, disabling it: ...`，没有 bind 失败，文件里 `enabled` 变 `false`，
sstp 的 18471 正常监听；第二次重启日志里不再出现 ikev2。页面侧 `GET /vpn/services` 的 IKEv2 行
没有启用表单、只有原因说明，伪造 `POST /vpn/service/save protocol=ikev2 enabled=1` 返回该原因
（含 `500/4500` 与 `strongSwan`），不会去监听端口。

未验证：真实 strongSwan 在同一台机器上占住 500/4500 后再点启用（本机没有 Linux + charon）；
Windows IKEEXT 的占用只在真实 nps 上观察到了 bind 失败的原始错误，没有单独抓包确认。

## 0.37.0 直连模式：VPN 不再需要边界机，并给出后端探测

**现象**：客户端一直只报「尝试的 VPN 隧道失败」，改完 `bind=` 也没变好。按 0.36.x 的做法，
服务端直通把公网 443 转给 `127.0.0.1:10443`，守护进程必须正好听在 10443 上——这一条中继
链路本身就有两个副作用：守护进程看到的对端一律是 `127.0.0.1`，以及只要 accel-pppd 没起，
客户端拿到的就是一句没有任何信息量的失败。

**根因**：把「单机部署」硬套进了「跨机中继」的模型。服务端直通本来是给「守护进程在另一台
内网机器上」准备的，但绝大多数部署里 nps 和守护进程就在同一台有公网 IP 的服务器上，这台
机器本身就已经是边界机，中间那一层既没必要又有代价。

**改法**：

- `server/vpn/relay.go`：引入 `ModeDirect` / `ModeRelay` 两种拓扑。直连时 nps 一个端口都不监听，
  公网端口由守护进程自己占；`CanDirect` 与 `CanRelay` 互补——GRE / ESP 只能直连，SOCKS5 两条路都不通。
  `RelayService` 增加 `mode` 字段，`RelayPort.Target` 在直连时被清空（留着会让人以为还在中继）。
- `server/vpn/probe.go`（新）：`ProbeBackend` 真的去拨目标端口。TCP 能给出确定结论
  （`ok` / `refused` / `timeout`），UDP 没有握手就如实说「探不出来」并给出 `ss` 命令，
  不编一个假结论。结论是机器码，页面按码取 `languages.xml` 词条，英文界面不会冒出中文。
- `server/vpn/service_store.go`：`Save` 接受 mode；直连时只做端口冲突检查并落盘，不启动监听。
  `Restore` 对直连条目只清理升级前残留的中继监听，不把它改成「已停用」。
- `web/controllers/vpn.go` + `views/vpn/services.html`：每行加拓扑下拉（只有两种都支持的协议才给选择），
  已启用的行显示「后端探测」结果与探测地址；未配置的协议默认按直连渲染。
- `server/vpn/plan.go`：`Request.Mode` 走同一套拓扑。直连时计划里不生成隧道，accel-pppd 的 `bind`
  留空让它按协议默认端口监听，步骤改成「不要有其他程序占 443」而不是「去建一条隧道」。

**验证**：真实 `nps.exe`（`web_port=18090`，`https_proxy_port=443`）实测：
服务端 VPN 页 5 行有拓扑字段、SSTP 行默认选中直连、PPTP 不再显示「只能边界机」；
直连启用 PPTP（1723）后 `vpn_services.json` 为 `mode=direct`、`target` 为空，且
`Get-NetTCPConnection -LocalPort 1723` 为空——nps 没有监听；直连启用 SSTP 443 被拦下并点名
`https_proxy_port`，换 1443 后启用成功、nps 仍不监听，页面显示「连接被拒绝」+ `127.0.0.1:1443`；
中继模式（1444 → `127.0.0.1:11444`）照旧真的在监听。REST 侧 `/api/v1/vpn/plan`：
直连返回 `mode=direct`、`tunnels=null`、配置里没有 10443；中继仍返回 1 条隧道与
`bind=127.0.0.1:10443`；PPTP 直连也不返回隧道。中英文两版页面 `Missing language string` 均为 0。
`go build` / `go vet` / `go test -count=1 ./server/... ./web/... ./lib/... ./client/...` 全通过，
新增 `probe_test.go` 8 个用例。

未验证：真实 accel-pppd / strongSwan 在本机直连监听（本机没有 Linux 边界机，只验证了「nps 不占端口」
与「探测如实报 refused」两端）；Windows SSTP 客户端对着直连模式的实际拨号。

## 0.37.1 UDP 后端探测：IKEv2 / L2TP 不再是一句「探不出来」

**现象**：服务端 VPN 页面对 IKEv2 只显示「UDP 没有握手，nps 探不出来，请到那台机器上用 ss 确认」。
IKEv2 / L2TP 的端口全是 UDP，于是这两个协议永远得不到任何结论，客户端报「VPN 隧道失败」时
后台帮不上任何忙——这正是 0.37.0 刚加探测功能要解决的问题，却在纯 UDP 协议上失效。

**根因**：0.37.0 把 UDP 一律当成「没有握手所以无法判断」。这是把「客户端拨号能不能通」
和「本机有没有进程绑这个端口」混成了一件事：前者确实要靠报文往返，后者有确定的系统答案。

**改法**：
- `server/vpn/probe.go`：新增两条能给出确定结论的枚举路径。
  Linux 读 `/proc/net/udp` 与 `/proc/net/udp6`（里面直接列着所有绑定），Windows 解析
  `netstat -ano -p udp`（Go 标准库没有等价的枚举接口，整表按 2 秒缓存，避免页面一次渲染
  为每个端口起一个进程）。两条都走不通时才退回 ICMP：发一个 0x00 字节，只有真的收到
  「端口不可达」才敢说没人听，其余情况仍如实回答「不确定」。
- 新增结论码 `udpbound` / `udpfree`，与 `udp`（不确定）区分开；`ProbeBackend` 先判断
  目标是否本机，只有本机才能用枚举法给出确定答案。
- `probeDirect` 对 UDP 也做端口对比：入口改成别的端口而守护进程仍停在默认端口时，
  报 `portmismatch` 并指出真正有进程绑定的那个端口。
- `web/controllers/vpn.go`：`applyProbe` 修掉「全通就压成通用 `ok`」——UDP 的 `udpbound`
  被吃掉后，页面上只剩「有进程在监听」，500 端口被系统自带的 IKE 服务占着也会显得像是
  我们的守护进程。现在保留它自己的码，词条里写明「看不出是哪个进程」。
- `languages.xml`：新增 `info-vpnprobeudpbound` / `info-vpnprobeudpfree`；
  `info-vpnprobeportmismatch` 与 `info-vpnprobeudp` 的措辞改成不越界断言。
- `probeDirect` / `localProbeAddrs`：直连探测逐个本机地址试（accel-pppd 的 `bind` 常写成
  具体网卡地址，只探 `127.0.0.1` 会把「正在监听」误报成「连接被拒绝」）。

**验证**：Windows 开发机上先跑一次性程序确认枚举可用——绑定的端口 `udpbound`、释放的端口
`udpfree`、`500`/`4500` 判为 `udpbound`（与 `netstat` 一致，本机由 IKEEXT 占用）。
真实 `nps.exe`（`web_port=18191`）用 `.codels/e2e/udpprobe.ps1` 跑 11 项断言全过：
IKEv2 直连启用 500 后页面结论为 `udpbound`（不再是「探不出结论」）、探测地址显示
`127.0.0.1:500`、入口改成随机端口后报 `portmismatch`。
单测新增 `TestProbeBackendUDPBinding`、`TestParseNetstatUDPPorts`、
`TestProbeDirectUDPDetectsPortMismatch`，`TestProcNetUDPHasPort` 改为校验端口集合。
`go build` / `go vet` / `gofmt -l` / `go test -count=1`（14 个包）全部通过。

未验证：Linux 的 `/proc/net/udp*` 读取路径只在 Windows 上跑过纯字符串解析用例（`/proc` 内容
是真实格式样本），没有在真实 Linux 上跑——本机没有可用的 Linux 环境（WSL 里没有 go）。
ICMP 回退的「收到端口不可达」分支在本机也拿不到（Windows 上 Go 不报 `WSAECONNRESET`），
两个平台的枚举路径都不可用时才会走到那里。

## 0.37.2 探测结论指向的命令从未上过页面

**现象**：服务端 VPN 页面只显示一句结论，例如 PPTP 的「连接被拒绝，这个端口上没有进程在监听」
以及 IKEv2 的「UDP 没有握手，nps 探不出来，请到那台机器上用提示里的 ss 命令确认」。用户照着
去找那条命令，页面上并没有——「提示」这个指向是空的，于是排查停在原地。

**根因**：`ProbeResult.Detail` 一直装着真正有用的东西（`portCheckHint` 生成的查占用命令、
ICMP 与拨号的原始错误），但三层都没把它传出去：`applyProbe` 只挑 OK/Code/Addr，
`vpnServiceRow` 没有对应字段，`services.html` 也只渲染结论词条。也就是说这条命令
**从 0.37.0 加入探测功能起就没在页面上出现过**。

**改法**：
- `server/vpn/probe.go`：`ProbeResult` 新增 `Cmd`，装的是命令行原文。它与 `Detail` 分开
  是因为 `Detail` 是中文诊断（给日志与 API），而 `Cmd` 会被原样渲染到中英文两个界面上。
  `refused` / `timeout` / `udp` / `udpfree` 之外的失败分支都填上，`ok` 与 `udpbound` 不填
  ——那两种结论已经回答了问题，再让人查占用是多余的。
- `web/controllers/vpn.go`：`vpnServiceRow` 增 `ProbeCmd` / `DaemonKey`；`applyProbe` 把
  `Cmd` 跟着结论走（多端口里哪条不通就给哪条的命令）；新增 `daemonKeyFor` 按协议给出
  守护进程词条——PPTP/L2TP/SSTP 是 accel-pppd，IKEv2/IPsec 是 strongSwan，SOCKS5 没有
  外部守护进程所以返回空。
- `web/views/vpn/services.html`：渲染 `Cmd`；守护进程提示的条件是 `ProbeCode != "ok"` 而
  不是 `!ProbeOK`——`udpbound` 的 `ProbeOK` 是 true，可它恰恰只说明「有人绑着」，
  500 上可能是系统自带的 IKE 服务，这时候最该告诉用户正主是谁。
- `server/vpn/relay.go`：`portCheckHint` 的 Windows 分支去掉「，再按 PID 查是哪个进程」。
  这句中文原本只进日志，`Cmd` 上了页面之后就会在英文界面露出来——这一条是自己引入
  又当场被英文界面断言抓到的。
- `languages.xml`：新增 `word-vpnprobecmd`（命令前缀）、`info-vpndaemon-accel`、
  `info-vpndaemon-strongswan`；`info-vpnprobeudp` 去掉「用提示里的命令」这种自指，
  改成「执行下方命令确认」。

**验证**：真实 `nps.exe`（`web_port=18201`，junction 链入仓库 `web`）+ Playwright 走系统
Edge（本机没有 Playwright 自带 chromium），启用 PPTP 直连 1723 与 IKEv2 直连 500/4500，
正好复现用户贴的两条提示。中文 7 项 + 英文 3 项断言全过：
- PPTP 行显示「连接被拒绝」+ `执行： netstat -ano -p tcp | findstr :1723` + accel-pppd 提示；
- IKEv2 行显示 `udpbound`（不再是「探不出结论」）+ strongSwan 提示；
- 切到英文界面后整页零中文，命令与守护进程提示仍在。

单测新增 `TestProbeFailureCarriesExecutableCommand`（refused 必须带命令、`ok` 不带、
命令里不能有汉字）与 `TestUDPPBoundHasNoCommand`。
`go build` / `go vet` / `gofmt -l` / `go test -count=1`（14 个包）全部通过。

未验证：`ProbeNoUDP` 分支的页面渲染在本机触发不了——Windows 的 netstat 枚举总能成功，
该分支只走到过单测；Linux 的 `ss -lnup` 命令文案没有在真实 Linux 上渲染过。

## 0.38.0 服务端 VPN：判定层收拢与服务页重排

**为什么要动**：这一层的判据被四个地方共用（后台开关、部署计划、启动恢复、后端探测），
但代码里有两套写法。`Save` 与 `Restore` 各判各的、连检查顺序都不一样，
0.36.0 到 0.36.5 那一串「页面显示已启用、实际没在监听」正是判据分叉的产物：
`Save` 早就不允许给 IKEv2 开中继了，`Restore` 却还照跑，于是每次启动都去抢 UDP 500 报错。
能力判定本身也散在两个文件里——`relay.go` 装着 `CanRelay` / `CanDirect` / 端口派生 /
绑定失败提示，`service_store.go` 装着 `npsOwnPorts` / `checkOwnPorts`，
`probe.go` 还要跨文件去取 `npsOwnPorts`。

**改法**：
- 新增 `server/vpn/capability.go`：把上述判定与提示全部收拢过来，`relay.go` 只剩数据面
  （监听、转发、会话回收）。同一件事在一个文件里说清楚，改判据时不会漏掉另一处。
- 新增 `evaluate(svc) outcome`，成为 `Save` 与 `Restore` 唯一的判据来源，返回
  `Protocol / Mode / Known / Ports / Block / Conflict`。判定顺序是有讲究的：
  **先看协议与拓扑，再看端口**——`TestServiceStoreRejectsEdgeOnly` 传的是空端口列表，
  期望拿到「不能中继」的原因，顺序反了就会拿到没有信息量的「no port to listen on」。
- `Save` / `Remove` 落盘失败时用 `restore()` 把**内存和监听一起**还原。原先只还原内存，
  而监听已经切到新状态了，落盘一失败就又回到「页面显示已启用、实际没在监听」。
- `Restore` 连**已停用**的未知协议也删掉。原先只删启用的，留下的那条会在页面上
  渲染成一行没有名字的协议，点启用还只会报「不支持」。
- 后端探测改并发。探测要真去拨号，目标在另一台机器且不可达时会等满 `probeTimeout`，
  六个入口串行探下来页面能卡住数秒；各条探测互不共享可变状态，直接开 goroutine。

**服务页重排**（原来一行塞了协议、状态、端口、整张表单、探测、流量、删除，多端口协议
一行能高到 200px）：
- 收成 5 列：协议（标题 + 场景 + 声明端口）/ 状态（徽章 + 探测）/ 端口配置 / 累计流量 / 删除。
  探测挪到状态列——徽章说「在跑」，下面就该说它在哪个地址上应答。
- 协议列表头从 `word-scheme`（「模式」）改成 `word-vpnprotocol`（「协议」）：那一列装的
  一直是协议名，而真正的「模式」下拉在配置列里。
- 声明端口留在协议列而不是配置列：GRE / ESP 没有端口、表单里根本不会出现，
  只有这里能提醒用户去防火墙按协议放行。
- 流量走 `changeunit`，不再显示 `1234567B` 这种原始字节。
- 新增表头词条 `word-vpnserviceconfig`（端口配置）；删除列表头补上 `word-vpndelete`。

**拓扑下拉给到所有能开表单的协议**：`HasMode` 原先是 `CanRelay && CanDirect`，
也就是只有 SSTP 有下拉，其余协议被悄悄钉死在直连。现在改成 `CanRelay || CanDirect`，
两个选项都摆出来，选到走不通的那条就地显示 `info-vpnedge*` 词条并禁用提交。
`info-vpnedge{pptp,l2tp,ipsec,ikev2}` 这批词条一直躺在 `languages.xml` 里没被引用过，
现在有了用处；直连时转发目标输入框一并隐藏（填了也会被忽略）。

**验证**：
- 单测新增 8 个：`TestEvaluateAgreesBetweenSaveAndRestore`（Save 接受的组合 Restore 必须保留、
  Save 拒绝的 Restore 必须关掉——这条不变式就是防 0.36.x 复发）、判定顺序、直连清 target、
  未知协议识别与清理、占用冲突提示、以及控制器侧 `TestServiceRowModeOptions`
  （六个协议各自的表单 / 警告词条）。
- 真实 `nps.exe`（`web_port=18141`，junction 链入仓库 `web`）+ Playwright 走系统 Edge：
  **31 项断言全过**（结构 14、交互 8、启用中继 5、启用直连 3、停用 1），页面错误 0。
  其中启中继那条推了真实字节进18451 → 18141 的转发，确认 `changeunit` 换算出单位；
  停用后 18451 确实关闭。
- 几何检查 12 项全过：无横向滚动、6 行 × 5 单元格、无单元格被撑破、无可见控件重叠。
  列宽在有探测时是 `[207,356,587,69,48]`，无探测时 `[257,63,819,93,35]`。
- `go build` / `go vet` / `gofmt -l` / `go test -count=1` 全部通过。

未验证：`persist()` 失败的回滚路径只在代码上成立，没有真的制造一次写盘失败（要让
`conf/vpn_services.json` 不可写，本机得先改目录权限）；并发探测的提速幅度没有量化，
只验证了结果与串行一致。

## 0.38.1 部署计划修正：accel-ppp 安装指令与 IKEv2 落地步骤

**背景**：用户实机反馈两条——`apt install accel-ppp` 报 `E: Unable to locate package`，
IKEv2（EAP）仍拨不通。以下事实全部拿一手材料核过，不是凭印象：

- `deb.debian.org pool/main/a/accel-ppp` 与 `archive.ubuntu.com pool/universe/a/accel-ppp`
  均 **404**，加上用户实机 apt 输出：Debian/Ubuntu 官方源根本没有这个包，
  计划里那句安装指令必然失败。
- accel-ppp 上游 README：构建只要 CMake ≥3.10 + OpenSSL + **PCRE2**；
  `contrib/accel-ppp.service` 的 ExecStart 是 `/usr/sbin/accel-pppd -d -p /var/run/accel-pppd.pid -c /etc/accel-ppp.conf`。
- Debian strongswan 6.1.0-2 的 `debian/control`：元包 `strongswan` 只拉 `charon-systemd` +
  `strongswan-swanctl`，**不含 `strongswan-pki`（pki 命令）**；`eap-mschapv2` 在
  `libcharon-extauth-plugins`、`eap-identity` 在 `libcharon-extra-plugins`，都不在依赖链上。
  缺任何一个，客户端拿到的都只是「尝试的 VPN 隧道失败」。
- Debian 的 `strongswan.service`（charon-systemd 包内）自带
  `ExecStartPost=/usr/sbin/swanctl --load-all --noprompt`，启动即加载配置。
- strongSwan 官方 Windows 文档（interop/windowsCertRequirements、interop/windowsClients）：
  网关证书**必须**带 `serverAuth` EKU（`pki --issue --flag serverAuth`）；IP 必须写成
  dNSName 型 SAN（`--san @x.x.x.x`，iPAddress 型 Windows 报 13801）；EAP-MSCHAPv2
  需要 `eap-identity` 插件；Windows 7+ 自带 IKEv2 客户端（EAP 用户名密码）。

**改动**：

- `plan.go`：新增 `accelInstallSteps()`（查源 → 编译 → 装 contrib 单元，prefix=/usr 对齐
  单元路径）与 `sanArg()`（IP 加 @ 前缀）；PPTP/L2TP/SSTP 三处安装步骤全部换用它，
  删掉「apt install accel-ppp」；IKEv2 步骤重写——点名装 `strongswan-pki` +
  `libcharon-extauth-plugins` + `libcharon-extra-plugins`、给出整段可照抄的 pki 命令
  （证书文件名与配置 `certs = <cn>.pem` 锁死、带 `--flag serverAuth --flag ikeIntermediate`、
  IP 走 `@` 前缀）、启动与自检三连（`swanctl --list-conns` / `ss -lnup` / `journalctl`）、
  CA 导入客户端信任、Windows/iOS 自带客户端的建连路径；ClientHint 纠正
  「Windows 需要 strongSwan/其他客户端」的错误说法；IPsec 分支补安装步骤
  （IKEv1 PSK 不需要 pki 与 EAP 插件，元包就够）。
- `languages.xml`：`info-vpndaemon-accel` / `info-vpndaemon-strongswan` 改成与上面一致的
  说法（中英各一条），不再教人装源里没有的包。
- `lib/version` → 0.38.1。

**验证**：

- 新增 `plan_ikev2_test.go` 5 个用例：证书步骤↔配置文件名锁死 + serverAuth + `@` 前缀
 （IP 与域名各跑一遍）、三个包必须点名、客户端提示与 CA 导入、三个 accel 协议的步骤里
  不得出现 `apt install accel-ppp` 且必须含 policy / 编译 / 单元三件套、`sanArg`。
- 真实 `nps.exe`（`web_port=18199`，junction 链入仓库 `web`）登录后 POST `/vpn/plan`：
  ikev2 页 10 项、sstp 页 6 项断言全过（含 `--san @156.238.229.201`、
  `certs = 156.238.229.201.pem`、`strongswan-pki`、`apt-cache policy accel-ppp`、
  页面不再出现 `apt install accel-ppp`）。
- `go build` / `go vet` / `gofmt -l` / `go test -count=1`（14 包）全通过。

未验证：真实 Linux 上的 accel-ppp 编译安装与 strongSwan 实际拨号（本机没有 Linux
边界机）；RHEL 系的 strongSwan 包拆分没查（只核了 Debian 的 control），步骤里用
`pki --version` 自检兜底。

## 0.39.0 服务端 VPN 一键部署（免手工装环境）

**问题**：0.38.1 的安装步骤已经从错误的 `apt install accel-ppp` 改成「查源 / 编译 /
装 systemd 单元」三段命令，但仍然要用户自己贴进终端。实际反馈是 apt 报
`Unable to locate package` 之后就停在那里，后台一直显示
`127.0.0.1:1443 连接被拒绝` —— 因为服务器上确实没有进程在监听。

**新增**：

- `server/vpn/env.go`：`InspectBackend(protocol)` 给出本机现状 —— 后端名、二进制
  路径、配置路径、systemd 单元名、是否已安装、是否 active，以及「能不能一键部署」
  的机器码原因（`os` / `root` / `nosystemd` / `nobackend`）。判定顺序是先平台与
  权限、再看装没装：反过来先报「未安装」，用户会去装一遍才发现根本没有 root。
- `server/vpn/deploy.go`：把同样的命令交给 nps 自己跑。`StartDeploy(protocol, conf)`
  起一个后台任务，步骤依次是查源 → 装包或 `deps/source/configure/build/installbin`
  → 装 systemd 单元 → 写配置 → `systemctl enable --now` → 校验 active。源里有包
  就直接装、没有才编译，编译那几步显示成 skip。任何一步失败立即停下并把剩余步骤
  标 skip，避免后续报错把真正的原因埋掉。写配置前把原文件备份成 `.bak`。
- 前置条件不满足时返回 `EnvBlockedError`，页面按机器码取词条显示原因，不摆一个
  点了必然失败的按钮。
- `web/controllers/vpn.go`：`POST /vpn/service/deploy` 生成配置（账号取自「账号
  管理」、`public_host` 取自当前访问地址、上报地址与 `api_key` 自动填充）、启动
  任务，并把入口按直连模式记成已启用；`GET /vpn/service/deploy/status` 返回任务
  进度供轮询。中继模式直接拒绝：守护进程要绑在「端口+10000」上，那台机器多半不在
  这台主机。
- 页面：配置列上方显示「后端已就绪 / 一键安装并启用 / 不能部署的原因」，任务跑起来
  后逐步显示每个步骤的状态、命令原文与输出尾部（编译错误在最后几十行），成功后
  整页刷新让探测跟着更新。
- `languages.xml` 新增 22 条中英词条（4 个环境原因、3 个任务状态、5 个步骤状态、
  12 个步骤名）。
- 新增 `TestVpnDeployLangKeysDefined` 锁住「步骤名 / 状态 / 环境原因 ↔ 词条」：
  这些 key 在模板里是 `word-vpndeploystep{{.Key}}` 拼出来的，静态扫描抓不到。

**验证**：

- `server/vpn` 新增 8 个用例：四类环境原因、非 Linux 优先判定、SOCKS5 无后端、
  已装且在跑、`EnvBlockedError` 带协议与原因、已在运行时拒绝重复部署、步骤清单随
  systemd 与后端变化、输出截断保留尾部、写配置前备份、包管理器回落。
- 真实 `nps.exe`（`web_port=18211`，junction 链入仓库 `web`）+ 10 项断言全过：
  Windows 上 SSTP / PPTP 等行显示「一键部署只能在 Linux 上进行」的原因、不渲染
  部署按钮、`POST /vpn/service/deploy` 不崩且页面正常、`status` 返回
  `{"found":false}`、页面无 `Missing language string`。
- `go build` / `go vet` / `go test -count=1`（14 包）全通过。

未验证：真实 Linux 上的安装与编译（本机没有 Linux 机器，`apt-get` / `cmake` /
`systemctl` 三步只用用例覆盖到命令拼装与门禁，没有真跑过）；strongSwan 的「一键」
只覆盖到写 `swanctl.conf` + `swanctl --load-all`，Debian 包拆分仍需手工补
`strongswan-pki` 之类，这条路径会走到
`automatic build is only implemented for accel-ppp` 的分支。

## 0.39.0 真机验证（Ubuntu 22.04 / accel-ppp 源码编译）

前面的 0.39.0 只做到「生成配置 + 门禁」，真实 Linux 上没跑过。这一轮在
一台 Ubuntu 22.04（x86_64、root）上把整条链路跑通了，并据此修掉 6 个
只有真机才暴露的问题：

- **SSTP 选项名错**：accel-pppd 认的是 `ssl-pemfile` / `ssl-keyfile`，
  不是 `ssl-cert` / `ssl-key`；而且不写 `accept=ssl` 时它**完全不建 SSL_CTX**，
  客户端拿到的是一句 HTTP 404，Windows 只说「尝试的 VPN 隧道失败」。
  源码里 `ssl_load_config()` 只在 `accept` 含 `ssl` 时才走 TLS。
- **`bind` 不接受端口**：`bind=127.0.0.1:10443` 会被 `inet_pton` 判成非法地址、
  静默退回 `INADDR_ANY`，端口仍取默认值（SSTP=443），于是去抢 nps 已经占着的 443。
  改成 `bind` 与 `port` 分开写（`splitBind`）。
- **缺 `[client-ip-range]`**：不写这个段 accel-pppd 会拒绝所有接入；写成内网段
  （`10.8.0.0/24`）会把公网客户端全挡掉，日志是 `IP is out of client-ip-range`。
  这个段是「允许接入的来源」，不是分配池，正确值是 `0.0.0.0/0`。
- **账号必须独立成文件**：`[chap-secrets]` 段只认一个文件路径，把
  `用户=*密码` 直接写进配置等于没有账号。改为写 chap-secrets 文件，
  并在 `[modules]` 里启用 `chap-secrets` 模块。
- **一份配置要能装多个协议**：accel-pppd 只有一份配置，部署 SSTP 不能把 PPTP
  的段冲掉。新增 `ExtraProtocols`，同机已启用的 accel 协议一起写进配置。
- **已安装就不再拒绝部署**：原来 `StartDeploy` 见「已安装且运行」直接报错，
  等于装好之后后台再也改不动端口/账号/协议。改为 `Reconfigure` 模式：跳过装包与
  编译，只重写配置 → `systemctl restart` → 校验。`enable --now` 对已 active 的
  服务不会重启，所以必须显式 `restart`。

**真机验证结果**（`156.238.229.201`，公网可达）：

- SSTP：真实 `SSTP_DUPLEX_POST` 经 TLS 返回 `200`，证书 `CN=156.238.229.201`、
  带 `serverAuth` EKU
- PPTP：真实 SCCRQ 控制报文收到 SCCRP（`ctrl=2`），GRE 模块可用
- 同一份配置里 SSTP(1443) 与 PPTP(1723) 同时监听，两个协议各自握手成功
- 页面一键部署：登录 → `POST /vpn/service/deploy` → 步骤 `check`/`unit` 为 skip、
  `config` 写入 4 个文件、`start` 执行 `systemctl restart accel-ppp`、
  `verify` 报出实际监听端口
- IKEv2：清掉两条早期遗留的 UDP 500/4500 隧道后，strongSwan 绑定 500/4500，
  `ikev2-eap` 完成真实 `IKE_SA_INIT` 往返
  （协商 `AES_CBC_128/HMAC_SHA2_256_128/CURVE_25519`）

**未验证**：Windows 自带 IKEv2 客户端的 EAP 凭据在非交互环境下无法注入
（`rasdial` 报 703），所以 IKEv2 只验到 `IKE_SA_INIT`，没做完整 EAP 认证与
隧道建立；SSTP / PPTP 也只到协议握手层，没有用真实客户端完整拨号上网。
## 0.40.0 服务端 VPN 真机可用性：采集改主动拉取、部署补 MSS 钳制

这一版全部来自 `156.238.229.201` 上的真实拨号验证，不是推演。

### 会话上报改为主动采集

原来的做法是让 accel-ppp 在会话上下线时跑 `ip-up` / `ip-down` 脚本，把会话 POST 回
`/api/v1/vpn/sessions`。实机一验就散：

- accel-ppp 传给脚本的环境变量只有 `PEERNAME`、`CALLING_SID`、`CALLED_SID`，
  **没有 `IFNAME`、没有分配地址**；脚本按 `USER` / `IFNAME` / `IP` / `PEER_ADDR` 取值
  全是空串，`report()` 第一句 `[ -z "$USER_NAME" ] && return 0` 直接返回，
  所以「在线客户端」永远是 0；
- `ip-up` 只认 `[ppp]` 全局段：写进 `[pptp]` 会被静默忽略（实测标记脚本一次没执行），
  一份配置带多个协议时根本区分不出协议名；
- 会话信息在 argv 里（`$1` 接口、`$4` 网关、`$5` 分配地址、`$6` 客户端公网 IP），
  下线时才给 `BYTES_RCVD` / `BYTES_SENT`。

现在由 nps 主动拉：

- `server/vpn/collector.go`：每 10 秒执行 `accel-cmd show sessions`，取
  `ifname / username / calling-sid / ip / type / state`，`type` 就是协议名（`pptp`、`sstp`）；
- 流量直接读 `/sys/class/net/<ifname>/statistics/{rx,tx}_bytes`（同机，不用脚本）；
- 会话消失时补一条 `closed`，把最后采到的字节数并进账号累计；
- `[cli]` 的地址与密码从 `accel-ppp.conf` 读，不另存一份——一键部署、手工改配置、
  换端口之后永远对得上；
- 缓存凭据在 `accel-cmd` 失败时立即失效：部署重写 `[cli]` 密码后，否则会一直用坏密码
  重试，页面永远显示 0 个在线（实测踩到，`TestCollectorReloadsCLIAfterFailure` 锁住）。

生成配置里随之**不再写 `ip-up` / `[pppd-compat]`**，改为写 `[cli]`（只监听
`127.0.0.1:2001`）。`accounting.go` 整个删除。

### 部署补「网络」步骤：转发 + SNAT + MSS 钳制

实机表现是「能拨上、能 ping 通网关、网页一直转圈」。原因有两层：

- 没有 `net.ipv4.ip_forward` 与 `MASQUERADE` 时内网地址出不去；
- accel-pppd 建的 `ppp0` MTU 是 **1396**，Windows 按 **1400** 发包，
  1397~1400 的 TLS 包在服务端被静默丢弃。实测 `ping -f -l 1372` 通过、`1380` 就
  「需要拆分」，而 `ppp0` 无论配置里写 `mtu=1400` 还是 `1404`，内核侧都是 1396
  （accel-pppd 自己扣了 4 字节），所以只能靠 **MSS 钳制**让客户端自己收敛。

一键部署新增 `network` 步骤，落三个文件并 `systemctl enable --now nps-vpn-net.service`：
`/etc/sysctl.d/99-nps-vpn.conf`、`/usr/local/bin/nps-vpn-net.sh`、
`/etc/systemd/system/nps-vpn-net.service`。规则写成开机单元而不是直接 `iptables`，
省掉再装 `iptables-persistent`。手工部署的步骤文本换成 `snatStep()`，
同时给出这三条命令。

### SSTP 只能用 443

Windows / iOS / Android 自带的 SSTP 客户端**固定连 443**，界面上没有端口设置项。
实测服务端听在 1443 时，Windows 报「远程计算机拒绝连接」；把 `[sstp] port=443`
并且让 nps 把 443 让出来（`https_proxy_port` 留空）之后，5 秒拨通。

因此 `ownPortConflict` 对 `sstp` + 443 不再建议「改成 1443」——照做客户端根本连不上；
只给一条路：把占用 443 的那项配置留空。计划里另加两条警告：SSTP 客户端固定 443、
自签证书必须带 `serverAuth`（缺了 Windows 报 `0x800B0109`）。

`listeningPorts()` 的 verify 输出带上进程名，避免把 strongSwan charon 占着的
UDP 500/4500 算到 accel-pppd 头上。

### 真机验证（公网，Windows Server 2025 客户端）

- **PPTP**：`rasdial` 拨号成功，分到 `192.168.100.6`，默认路由指向隧道，
  IPv4 出口变成 `156.238.229.201`；补 MSS 钳制前 `https://www.baidu.com` 25 秒超时，
  补上之后 baidu / github / ipify 全部 `200`，1MB 下载 164KB/s、5MB 下载 143KB/s
- **SSTP**：证书换成带 `serverAuth` 的之后，Windows `rasdial` 5 秒拨通，
  分到 `192.168.100.2`，3MB 下载 1.7MB/s
- **采集**：两种协议都能显示——`protocol: pptp` / `protocol: sstp`、`user: admin`、
  `client_ip: 59.58.246.134`、`vpn_ip`、`rx/tx` 与实测流量吻合
- **一键部署**：页面触发后 `check`/`unit` skip、`config` 写配置与 chap-secrets、
  `start` 重启、`network` 显示「forwarding + SNAT 192.168.100.0/24 + MSS clamp applied at boot」、
  `verify` 报 `tcp/0.0.0.0:443 (accel-pppd)`
- **多协议共存**：启用 PPTP 再部署后，同一份配置里 `[pptp]`、`[sstp]`、`[cli]` 并存，
  1723 与 443 同时监听

**未验证**：Windows 自带 IKEv2 客户端的 EAP 凭据在非交互环境注入不了（`rasdial` 报 703），
IKEv2 仍只到 `IKE_SA_INIT`；macOS / iOS / Android 客户端没实测；
`nps-vpn-net.service` 的开机重放只在 `systemctl enable --now` 层面验证，没重启机器。

---

## 0.41.0 Antigravity 反代：Google 账号一键登录

**背景**：参考 lbjlaq/Antigravity-Manager，让 nps 的 AI 反代除了 Gemini API key 之外，
还能用 Google 账号登录后直接走 Antigravity（cloudcode-pa v1internal）上游。

### 协议

从参考实现（`.codels/agref`）里取出并核对的三条硬事实：

- 请求必须是信封形态：`{"project","requestId","request","model","userAgent"}`，
  裸 `{contents, generationConfig}` 会被上游回 `400 Unknown name "contents"`
- 响应外面还包一层 `{"response": ...}`，流式每块也是
- 出站 UA 必须是 `antigravity/hub/<ver> (aidev_client; os_type=...; arch=amd64; cl=...)`，
  版本号低于官方基线会 403

`requestId` 的形状 `agent/<16hex>/<unix ms>/<8hex>/0`，与官方 SDK 一致。

### 实现

- `server/aiproxy/antigravity.go`（新）：账号表（`conf/antigravity_accounts.json`，0600）、
  OAuth 授权码流程（`access_type=offline` + `prompt=consent` 才拿得到 refresh_token）、
  token 刷新（提前 5 分钟、401 时强制刷一次重试）、`loadCodeAssist` 取 project、
  `fetchAvailableModels` 取模型清单、`Call()` 发信封并回传原始响应
- 登录回调：默认在 `127.0.0.1:14540` 起监听（`ai_proxy_ag_callback_port`），
  同机部署时点完授权即完成；服务器部署时页面给粘贴框，`CompleteLogin` 同时接受
  裸 code、整条回调 URL、`code=..&state=..` 三种输入，带 state 就校验
- `server/aiproxy/proxy.go`：有账号时 `authorize` 不再要求 `ai_proxy_key`；
  `callModel` 走 Antigravity；`unwrapAgResponse` 统一剥掉 `response` 层（对 Gemini
  官方响应是恒等变换）；`/v1/models` 直接返回账号模型清单
- `web/controllers/ai.go`：`AgLoginStart` / `AgLoginComplete` / `AgLogout` / `AgStatus`
- `web/views/ai/index.html`：Antigravity 面板（账号表 + 一键登录 + 粘贴框）
- `conf/nps.conf`：`ai_proxy_antigravity=on`、`ai_proxy_ag_callback_port=14540`

### 验证

- 单测 11 个：信封字段与 `requestId` 形状、`response` 层剥离（包了/没包两种）、
  三种回调输入解析、模型兜底（gpt-4o → flash 档、claude-* 透传）、
  账号表落盘/重载/带 BOM/删除、完整登录（假 Google：token+userinfo+loadCodeAssist+
  fetchAvailableModels）、缺 refresh_token 的报错、`Call` 发信封并带官方 UA、
  401 后刷新重试（恰好一次）、无账号时的错误
- 真实进程（`web_port=18221`, `ai_proxy_port=18222`, `ai_proxy_antigravity=on`）：
  - `/ai/index` 200，含 Antigravity 面板与登录按钮，无 `Missing language string`
  - `POST /ai/agloginstart` 返回的授权地址带 `client_id`、`state`、
    `access_type=offline`、`redirect_uri=http://localhost:14540/oauth-callback`
  - 用伪造的 code 调 `/ai/aglogincomplete`，nps 真的打到了 Google：
    返回 `token exchange failed: invalid_grant Malformed auth code.`
  - 预置账号文件后：页面显示账号行与删除按钮；`/v1/models` 在**没有 ai_proxy_key**
    的情况下返回该账号的两个模型；`/ai/aglogout` 后账号清空；无账号无 key 时
    401 并在消息里点出「可以在 AI 反代页登录 Google 账号」

**未验证**：真实 Google 账号的完整授权（本机到 `accounts.google.com` 与
`cloudcode-pa.googleapis.com` 不通，只能用伪造 code 证明 token 端点可达）；
`fetchAvailableModels` 返回的真实模型清单形状（假上游按参考实现的字段名构造）。

## 0.41.1 Antigravity 模型清单修复 + 后台设置凭据 + 登录状态

**问题一（获取不到可用模型）**：`v1internal:fetchAvailableModels` 响应里的 `models`
是**以模型 id 为键的对象**，不是数组。0.41.0 按 `[]struct{Id}` 解析，每次解都失败 →
`acc.Models` 永远为空 → `/v1/models` 回退到 Gemini 官方端点、账号登录后仍拿不到模型。

- 新增 `parseAvailableModels`：`models` 同时兼容对象与数组；可用集合优先取
  `agentModelSorts` / `imageGenerationModelIds` / `tieredModelIds`，都没有才退回
  `models` 的键；`disabled:true`、id 含 `-disabled`、以及 `deprecatedModelIds` 里的都剔除
- `fetchModels` 改为返回 error，失败原因记进 `modelsErr`，页面直接显示
- 新增 `RefreshModels`（立即重拉、落盘）与 `EnsureModels`（`/v1/models` 遇到空清单时
  补拉，60 秒冷却，避免被客户端每个请求打穿）
- 端点顺序按参考实现改为 `daily` → `daily.sandbox`（prod 早已从推理端点移除）

**问题二（网页上没地方设 API Key）**：`ai_proxy_key` 只能手改 nps.conf 重启。

- 新增 `POST /ai/saveauth`：写 `ai_proxy_key` / `ai_proxy_token` / `ai_proxy_allow_ip`
  到 nps.conf，并立即热更新到运行中的代理（`Proxy.UpdateAuth`，读写锁保护，
  请求路径改读 `authState()`，避免与热更新竞态）
- 语义：输入框**留空 = 不改**，勾「清除」才写空，避免改白名单时顺手清掉 key
- 配置校验放宽：只配 `ai_proxy_token` 不配 `ai_proxy_key` 现在是合法组合
  （上游凭据走 Antigravity 账号或客户端自带 key），旧规则会在启动时直接拒绝
- 页面新增「访问凭据」面板（三个输入框 + 保存 + 状态提示）

**问题三（看不到账号登录状态）**

- `AgAccountView` 新增 `Status` / `StatusHint`：`ok` 可用、`refresh` 令牌待刷新、
  `incomplete` 缺 project_id（推理必失败）；新增 `AgManager.Status()` 汇总
  账号数 / 可用数 / 模型数 / 模型错误
- 页面新增状态条（已登录 / 未登录、账号数、模型数、可用数）、告警条（模型拉取失败原因）、
  「刷新模型」按钮、账号表新增「登录状态」列

**验证**：新增 11 个用例（对象/数组形态解析、禁用与 deprecated 剔除、冷却与手动刷新、
落盘重载、三种账号状态、空表状态、`keepOrSet` / 白名单规整 / 注入拦截 / 写盘回读）。
真实进程 + HTTP 24 项断言与「预置账号」16 项断言全过：页面 200、无 `Missing language string`、
保存后 nps.conf 三键落盘且代理立即生效（无令牌 401 / 错令牌 401 / 正确令牌 200）、
留空不改、勾选才清空、账号状态 JSON 与 HTML 徽章一致、模型为空时
`/v1/models` 回退返回 18 个别名而不是空数组。

---

## 0.42.0 Antigravity 账号被拒处理 + 下游多 API Key

**问题一（403 Verify your account 被当成「API Key 无效」）**

Google 对某个账号回 `403 {"error":{"message":"Verify your account to continue."}}` 时，
旧逻辑把它当成令牌问题：先强制刷新令牌重试一次（注定再失败），再把上游的 403 原样
转给客户端。客户端侧把 401/403 一律显示成「API Key 无效」，于是用户去改自己的 key，
而真正的原因在上游账号。

- `callWith` 区分两种 401/403：读错误体认出「账号本身被拒」（`agAccountBlockHint`：
  `Verify your account` / 账号停用 / 地区不可用）→ 直接返回 `agBlockedError`，
  **不再白刷一次令牌**；其余 403（UA 指纹、模型不可用）原样交回，401 才刷新重试
- `AgAccount` 新增 `blocked` / `blocked_hint` / `blocked_at` 并落盘；冷却 10 分钟内
  `pickAccounts` 跳过它。页面账号状态多一档「被 Google 拒绝」，状态条单独计数
- `Call` 改为多账号：被拒、拉限流（429）都会换下一个账号；全都被拒时返回
  `agBlockedError`，由 `writeCallError` 用 **502 + `antigravity_account_blocked`**
  报出去（不用 403，避免客户端说「key 无效」），消息里点名账号与原因、并提示怎么处理
- 后台新增 `POST /ai/agreset`（页面「重新检查账号」）：清掉被拒标记立刻重试，
  不必等冷却，也不必重启 nps

**问题二（下游只有一个共享令牌）**

- 新增 `server/aiproxy/keys.go`：`conf/ai_proxy_keys.json`（0600）存多把 key，
  每把有名称、状态、创建时间、调用次数、最后使用时间；`Verify` 逐把常量时间比较，
  停用后立刻失效；用量按 1 分钟节流落盘
- `authorize` 改为「`ai_proxy_token` 或多个启用的 key，任一有效即可」；识别为本服务
  凭据后不再当上游 Gemini key 用（`x-api-key` 与 `Authorization: Bearer` 两种写法都认）
- 后台新增 `KeyAdd` / `KeyToggle` / `KeyRemove`；完整 key 只在新增时返回一次，
  列表只显示头尾。页面新增「下游 API Key」面板：名称与 key 输入框、新增、启停、删除
- 启动顺序：`StartKeysFromConfig()` 在 `StartFromConfig()` 之前（代理构造时取它）

**验证**：新增 9 个用例（被拒账号换号 + 不再重试 + 状态汇总、全部被拒报原因且只打一次上游、
`ResetBlocked`、key 生命周期与重启、key 校验、Touch 计数、多 key 鉴权与共享令牌并存、
列表字段不泄漏明文）。真实进程 + HTTP 断言覆盖：页面渲染、账号被拒徽章与告警条、
新增/停用/删除 key、停用后立即 401、`/v1/chat/completions` 用 key 正常返回、
上游 403 verify 时返回 502 与错误码。

---

## 0.42.1 保留 Gemini 思考签名（thought_signature），修工具轮 400

**问题**：用工具调用时上游报 `Function call is missing a thought_signature in functionCall parts`。
Gemini 3 要求把历史里 `functionCall` part 的 `thoughtSignature` 原样带回，OpenAI 协议没有这个字段，
我们转换时把它丢了，工具第二轮必然 400。

- 响应侧：`geminiPart` 新增 `thoughtSignature`（同时接 snake_case 的 `thought_signature`）。
  签名编进 OpenAI 的 `tool_call_id`（`call_<hex>_ts_<base64url>`），不依赖内存缓存、重启不丢；
  一个工具轮只认一个签名，并且只挂到首个 `functionCall` 上（上游规范：其余 part 必须缺席），
  签名原本在文本 / 思考 part 上时也一样移到首个函数调用
- 请求侧：`buildGeminiRequest` 从回传的 `tool_call_id` 解出签名放回首个 `functionCall` part；
  历史里确实没有签名（旧版本产生的会话、客户端丢了 id）时补官方哨兵
  `skip_thought_signature_validator`，让请求能过而不是整轮 400
- `thought: true` 的 part 不再当正文输出（此前思考过程会混进回答）

**验证**：新增 7 个用例，覆盖签名往返（响应 → id → 请求 part）、签名在文本 part 时迁移、
哨兵兜底、多个 tool_call 只有首个带签名、流式 SSE 的 tool_call id 携带签名、外来 id 安全返回空。

---