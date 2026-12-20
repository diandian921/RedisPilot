# 私有只读部署

- 开发时从工程根执行 `sh scripts/dev.sh`。独立二进制、临时状态目录和 stdio 随进程退出清理。不会解析用户 PATH 中的 RedisPilot 包装命令。
- 受信任的主机管理员在工程外准备 0700 私有目录，确认容器不能读取该目录。以 packaging/readers.example.json 为模板，把 CLI list 中核实过的稳定 ID、别名、DB 和前缀逐一固定。每个客户端单独列出获准目标。一般只读目标显式授予 read 或 scan，仅准元数据的目标使用 inspect。禁止从说明猜权限。
- 用 Python 3.11 以上运行 `python3 scripts/readers.py --binary "$bin" --state "$state" --plan "$plan" --out "$private/clients.next" --hours 24` 预览。确认后加 `--apply`，只写新文件。凭据只向对应客户端安全交付。同范围换令牌用同目录原子替换 clients，然后核对旧身份拒绝、新身份可见清单。角色、目标或客户端集合变化时重启服务。先检查客户端的 credential helper 支持轮换。
- 准备私有 clients、server.pem、server.key。证书覆盖回环地址和容器网关。在确定来源且已校验归档后，用独立核实的可执行文件摘要运行 `python3 scripts/deploy.py --root "$private" --binary "$bin" --sha256 "$sha"` 生成版本目录和 LaunchAgent 模板。模板使用回环 TLS，不带管理和写删参数。不会修改启动项或运行服务。保留旧版本的启动定义、客户端文件和状态备份，先核对新版本两个客户端的可见范围、读权限和撤权。异常时停止新服务，恢复上一套匹配的版本和配置，再核对权限。
- Skill 只更新真实的 Codex 安装根，保留 Claude Code 相对链接，启用本地 Skill 后服务指定 -no-skill。版本检查、更新及回退见[使用手册](../docs/guide.md#skill-与插件)。
- HTTPS 仅覆盖客户端到服务。上游另行核验 TLS、证书以及只读 Redis ACL。模板不包含内网地址、密码、私有适配器或上游明文例外。
