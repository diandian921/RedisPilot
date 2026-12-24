## 凭据接入与连接维护

1. 查重后区分客户端身份和 Redis 认证。HTTP 共享服务的客户端仅向管理员申请最小 reader 身份。Redis 目标、密码和授权由服务端维护。没有服务端 CLI 或可信凭据来源时，列出缺少的步骤并停止，说明无法完成接入。清单不含某个别名只表示当前身份不可见，不能断言它未登记。先由管理员查重。不得索要明文、打印环境、读取项目配置、复制钥匙串或把秘密放进聊天、命令参数、地址、描述及日志。
2. 经授权由目标主机的操作者核对别名、地址、十进制 DB、字面前缀、ACL 用户及 TLS。远端密码认证默认启用 TLS，校验证书和主机名。不要为了连通而降级。仅已核验的免密目标可选 `-auth none`。
3. 由可信启动环境提供 `-auth env -env REDISPILOT_SECRET_SAMPLE` 引用，CLI 和实际服务都须获得该引用。托管密码用本机 `add -auth keychain` 隐藏输入，或由可信工具通过标准输入提供。无钥匙串时先确认受控引用是否可用。新增只读连接明确带 `-read-only`，例如由管理员在服务主机替换示例参数后执行下列命令。不要自行执行配置变更。

```sh
redispilot -dir "$state" add -name lab -address cache.example.invalid:6379 -tls -db 1 -prefix demo: -auth env -env REDISPILOT_SECRET_SAMPLE -read-only
redispilot -dir "$state" test -name lab
```

4. 跨主机迁移的 export 不含地址、前缀、密码及引用。用 `import -file` 选择一个别名，重新指定目标、DB、前缀和凭据，匹配 TLS 和 ACL，生成新的只读记录。不要覆盖同名连接。另一条可选路径是 CLI 用 `approve` 预批免密或环境引用，管理端仅从 approved 按 name 和 revision 调用 add_connection。禁止把托管密码交给 approve。update_connection 仅改说明，remove_connection 移除连接及专属托管密码，不删除缓存。
5. 先在服务主机用 `test -name` 检查，再在实际客户端刷新清单并对获准探针 inspect，核实 DB、前缀、读写权限。只有证据齐全才能报告接入成功。若认证失败，检查来源可用性、ACL 和证书，勿反复重试。钥匙串不可用时保留原记录。超时和权限拒绝均不能判定缓存不存在。
6. 换密先协调上游和管理员。授权后使用最新版本执行 `rotate -name lab -revision REV`，它不更改 Redis 服务器密码。环境引用变更须重启持有旧环境的服务。失败后重新核对当前 revision 和旧连接可用性，保留回退路径，不自动删旧凭据。断线后重新列出连接，不能重放结果未知的写删。

### 受控内网与换密

- 只有用户逐条确认目标、DB、字面前缀、只读权限并明确接受密码和数据不加密时，才在服务主机使用固定 RFC 1918 IPv4:端口。禁止自动把 TLS 失败改成明文。新建须同时带 `add -auth keychain -read-only -allow-private-plaintext`。禁止用环境引用、代理脚本或 MCP 绕过限制。
- 从明确只读免密 Unix 套接字迁移时，先执行 `migrate -name lab -revision REV -address IP:PORT -allow-private-plaintext` 预览。核对原范围、新目标和重新授权影响，获准后才加 `-apply`。新 ID 需要管理员重新绑定原有最小权限。不要自动停旧服务。
- Agent 可在已获授权的范围内查清单、预览、准备命令和验证。密码由操作者在可信终端隐藏输入或经可信来源直接送入标准输入。无安全输入通道就停在这一步，绝不让用户把密码交给模型。仅换密码用 `rotate`，不迁移、不改上游。完成后检查 `doctor -name lab`、实际客户端可见权限和获准探针，区分认证成功与扫描已验证。
