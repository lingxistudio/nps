# web api

> 新接入建议使用 `/api/v1` 的 REST 接口：JSON 请求体、标准 HTTP 方法、固定错误码，见 [REST API](restapi.md)。
> 下面这套表单式接口继续保留，供旧脚本使用。

需要开启请先去掉`nps.conf`中`auth_key`的注释并配置一个合适的密钥
## webAPI验证说明
- 采用auth_key的验证方式
- 在提交的每个请求后面附带两个参数，`auth_key` 和`timestamp`

```
auth_key的生成方式为：md5(配置文件中的auth_key+当前时间戳)
```

```
timestamp为当前时间戳
```
```
curl --request POST \
  --url http://127.0.0.1:8080/client/list \
  --data 'auth_key=2a0000d9229e7dbcf79dd0f5e04bb084&timestamp=1553045344&start=0&limit=10'
```
**注意：** 为保证安全，时间戳的有效范围为20秒内，所以每次提交请求必须重新生成。

## 获取服务端时间
由于服务端与api请求的客户端时间差异不能太大，所以提供了一个可以获取服务端时间的接口

```
POST /auth/gettime
```

## 获取服务端authKey

如果想获取authKey，服务端提供获取authKey的接口

```
POST /auth/getauthkey
```
将返回加密后的authKey，采用aes cbc加密，密钥为服务端配置文件中的`auth_crypt_key`，每次请求随机生成 IV 并作为 `iv` 字段一起返回。

三道闸门，任一不满足都只返回 `{"status":0,"msg":"..."}`：

- `auth_key` 必须已配置（留空时没有任何东西可取）；
- `auth_crypt_key` 必须是 16 位且不能是默认值（`1234567812345678`、`0123456789abcdef` 等）；
- 来源 IP 必须在 `auth_ip` 里；`auth_ip` 留空时只允许本机回环。

```json
{"status":1,"crypt_auth_key":"<hex 密文>","iv":"<hex IV>","crypt_type":"aes cbc"}
```

- 解密密钥长度128，即 16 字节的 `auth_crypt_key`
- 解密 IV 使用响应里的 `iv` 字段（旧版本固定用密钥当 IV，这是被移除的不安全做法）
- 补码方式pkcs5padding
- 解密串编码方式 十六进制

## 详细文档
- **[详见](webapi.md)** (感谢@avengexyz)
