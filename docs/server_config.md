# 服务端配置文件
- /etc/nps/conf/nps.conf

名称 | 含义
---|---
web_port | web管理端口
web_password | web界面管理密码
web_username | web界面管理账号
web_base_url | web管理主路径,用于将web管理置于代理子路径后面
bridge_port  | 服务端客户端通信端口
https_proxy_port | 域名代理https代理监听端口，留空不监听。与同机 nginx 抢 443 时会导致后启动的一方失败，nginx 占 443 就留空
http_proxy_port | 域名代理http代理监听端口，留空不监听。与同机 nginx 抢 80 时会导致后启动的一方失败，nginx 占 80 就留空
auth_key|web api 签名密钥，留空表示关闭这条登录/调用路径（不要留空后又配 auth_crypt_key）
bridge_type|客户端与服务端连接方式kcp或tcp
public_vkey|客户端以配置文件模式启动时的密钥，设置为空表示关闭客户端配置文件连接模式。少于 8 位或命中默认弱口令（如 123）时启动会直接禁用该模式
ip_limit|是否限制ip访问，true或false或忽略
flow_store_interval|服务端流量数据持久化间隔，单位分钟，忽略表示不持久化
log_level|日志输出级别
auth_crypt_key | 获取服务端authKey时的aes加密密钥，16位，不能使用默认值（1234567812345678 等），否则接口拒绝响应
auth_ip | 允许调用 `/auth/getauthkey` 的来源地址，逗号分隔，支持 CIDR 与前缀通配；留空表示只允许本机回环
p2p_ip| 服务端Ip，使用p2p模式必填
p2p_port|p2p模式开启的udp端口
pprof_ip|debug pprof 服务端ip
pprof_port|debug pprof 端口
disconnect_timeout|客户端连接超时，单位 5s，默认值 60，即 300s = 5mins
api_key|REST API（`/api/v1`）的调用密钥，留空表示关闭（除 `/api/v1/health` 外全部 503）
api_allow_ip|允许调用 REST API 的来源，逗号分隔，支持 CIDR 与前缀通配，留空表示不限制
api_rate_limit|每个来源每分钟的请求上限，忽略为 300，0 表示不限
api_read_only|true 表示 API 只读，写操作返回 403 read_only
ai_proxy_port|AI 反代监听端口（OpenAI 接口 / Gemini 上游），留空不启用；只填端口号等同 `0.0.0.0:<端口>`
ai_proxy_upstream|AI 反代的上游根地址，默认 `https://generativelanguage.googleapis.com`，`/v1beta` 由 nps 拼接
ai_proxy_key|上游 Gemini API Key；留空时由客户端在 `x-goog-api-key` 头里自带
ai_proxy_token|访问 AI 反代所需令牌，客户端用 `Authorization: Bearer` 出示；与上游 key 共用该头，因此只配令牌不配 key 会在启动时被拒绝
ai_proxy_allow_ip|AI 反代的来源白名单，逗号分隔，支持 CIDR 与前缀通配；留空且不配令牌等于任何人可用
ai_proxy_model|请求里的模型名认不出时使用的默认模型，默认 `gemini-2.5-flash`
ai_proxy_model_map|客户端模型名到 Gemini 模型名的映射，如 `gpt-4o=gemini-2.5-pro`，逗号分隔
ai_proxy_timeout|非流式请求的整体超时（秒），流式不设总超时
ai_proxy_max_body|请求体上限（KB），默认 4096
