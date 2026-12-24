# RedisPilot 1.3.0 · 本地验收清单

二进制未经签名或公证。使用前请核对归档和校验清单。发布状态以 GitHub Releases 为准。

## 1.3.0

仅本机 CLI 逐条启用固定私网 IPv4 明文认证，强制钥匙串和只读。套接字迁移默认预览，应用后须用新 ID 重新授权。

## 1.2.7

对 Redis 4/5 检查 INFO 双重确认、续页模式变化和无结果拒扫。确认未授权的 HELLO 不会触发兼容路径。

## 1.2.6

- 两种 macOS 发行包的部署目标均为 15.0。分别检查编译结果和归档内二进制的 Mach-O 最低系统版本。交叉编译不代表在对应架构上运行过。
- 用普通 CLI、严格 CLI 和 MCP 检查集群、Sentinel、未知模式、缺失模式、拒绝或不支持 HELLO、连接中断。三种入口都应报错，无结果页，不泄漏原始错误，不向目标发送 SCAN。独立实例首轮正常后切换为集群，续页也应拒绝。
- 在 1.2.5 服务仍运行时验证新版拒绝连接，退出或异常终止后验证恢复、MCP 握手和空闲回收。原版 1.2.5 Skill 文件未变，更新应跳过且不产生新备份，定制版本不得覆盖。

## 1.2.5

检查 scan 在独立实例上正常分页，在 Redis Cluster、Sentinel、未知模式及不支持 `HELLO 2` 的端点上报错且不输出页，CLI 与 MCP 结果一致。确认 1.2.4 共享服务退出后可切换到新版，异常退出后可恢复，1.2.4 原版 Skill 可更新和回退，自定义修改不被覆盖。1.2.4 的旧包以 GitHub Release 发布的归档为准。

## 1.2.4

用五个只读连接检查多目标任务。要求每条单独检查时，验证一次清单和五次独立 inspect，核实无遗漏后再答复。离线事件回归纳入 CI，真实模型测试按需运行。检查 1.2.3 共享服务退出后的版本切换及 1.2.2 至 1.2.3 原版 Skill 更新和回退。

## 1.2.3

仅升级依赖，工具行为和 Skill 不变。按完整验收回归，并确认 1.2.2 共享服务退出后可切换到 1.2.3。

## 1.2.2

对比超时、断连、错误帧、超限与正常响应，检查目标健康码和审计脱敏。对 Hash 单字段分别验证缺失、空值和普通值，确认脱敏后仍能区分字段是否存在。重启迁移库后使用原 ID 验证 reader，确认同名重建不继承旧权限。

## 1.2.1

检查参考页完整读取、一次清单复用、查询时序与 1.2.0 Skill 原子升级回退。真实模型验收按需运行，离线反例纳入 CI。

## 1.1.1

回归 Redis 7.2 超大 Hash、Set、SCAN、旧版字段名回退、游标模式绑定、中文分片和二进制快照，覆盖 70,000 字节、128 KiB 临界值和超过 1 MiB 拒绝。

## 1.1.2

验证同时间戳换令牌、角色与授权更新、旧会话失效、未变更身份、文件异常拒绝和审计脱敏。

## 1.2.0

16 个目标并发上限为 4。验证顺序、限流、取消、部分拒绝、不重试、嵌套事务、缺表和数据库已关闭时拒绝写入。

## 1.1.0 诊断与结构

- inspect 可选检查目标类型与剩余 TTL。显式内容检查要求 read，验证跨库、超长、非法编码、不可见目标、中途拒绝和结果不含原值。
- 验证调用方权限、前缀、审批、写入前复核与未知结果不重试。旧 Skill 仅允许整套已知原件升级，支持原子回退。

## 1.0.2 分发与质量

- macOS、Linux、Windows 分别构建 amd64 和 arm64，校验实际目标、清单和许可材料。arm64 仅交叉编译和审计，未做原生运行验收。
- 验证 Go 模块安装入口、Staticcheck 和六个构建目标的 govulncheck。远程标签工作流单独验证。

## 1.0.1 读取可靠性

- 检查跨页 UTF-8 和二进制还原、Hash 字段名分页、集合与键名跳过计数、Stream 批读与超限续读，以及连接满额和重名的区别。
- 核对 MCP 游标绑定、CLI 严格退出码、脱敏结果和普通响应 64 KiB 上限。详见[验收说明](docs/verification.md)。

## RC7 至 RC9

- RC7 覆盖显式空字段、稀疏前缀、严格分页、诊断与审计结果。
- RC8 覆盖集合分页、Stream 重复字段、跨 DB 元数据对比、越权拒绝和脱敏。
- RC9 区分公开 CI 与完整验收。增加原版 RC6 的升级回退演练，核对插件版本和分发清单。见 [更新记录](CHANGELOG.md) 与 [路线图](ROADMAP.md)。

## RC6 边界与交付

- main.go 作为命令入口，internal/app 负责命令与业务编排，按职责抽出 mcp、policy、registry、credentials、transport、redis、setup。skills/redispilot 保留唯一正文和五个参考页。
- 自动检查 reader 最小清单、过期与即时撤权、同名重建拒绝、两级限流、跨身份游标、双协议、原版 RC5 Skill 升级回退、两端插件加载及离线答复反例。
- 真实模型评测使用结构化事实与受限措辞，不能代表任意开放式回答都安全。个人配置和站点映射不随包分发。

## RC5 Skill 专项

- 仅一份 redispilot。自动门槛覆盖协议发现、正文摘要、关闭发布、安装冲突、精确四工具及缺键、缺字段、空值区分。旧版恢复加入 RC4。
- 自动验收不调用付费模型。真实模型单列验收，使用隔离目录、合成数据和新会话，记录主动加载正文、后续工具参数及结果。测试接入方式与常驻服务分开记录。
- [只读诊断评估](docs/guide.md#只读性能诊断评估)说明权限边界，不增加实例级工具。

## 沿用 RC4 质量门槛

- 入口为 `sh .verify/accept.sh`。默认与临时钥匙串 Go 测试各 85%，跨进程合并 90%，核心文件及指定函数逐项 95%。不按展示值舍入。范围和环境要求见[测试与打包](docs/verification.md)。
- 覆盖凭据写入失败、轮换回滚及清理失败，数据库损坏与迁移中断，审批容量及版本变化，WATCH 并发修改，写锁竞争，HTTP 身份和本机共享生命周期。关键场景须单独通过。
- 完整验收要求本次 dist/acceptance.* 内的 PASS。跨进程计数来自隔离测试构建，发布归档另跑双端矩阵。未将 Windows 实机及真人审批计入。

## RC3 回归范围

- setup 检查并发保存、排他创建、孤立托管标记、近上限的空卸载和旧版超限条目恢复。见 setup_test.go。
- 慢写期间独立读取其他实例，验证排队取消、撤权前后版本及 Redis 读取权限错误。见 isolation_test.go。
- Claude 三种模式均在持久授权撤销后以当前版本再次调用删除，检查明确拒绝及原值保留。见 .verify/linux_smoke.sh。

## 既有回归

- 安装与卸载核对托管区外的 TOML 属性和输出大小。DB 使用十进制表示，含前导零。
- 复核读取期间过期的字符串与 Hash。慢凭据按引用合并，查询可独立超时，移除后的旧池定期清理。固定 RESP2 目标跳过维护通知的自动端点探测。
- 升级恢复覆盖 0.3.0、RC1、RC2、RC3 和 RC4 正常退出与异常退出，验证新版本的 MCP 初始化。拒绝接管运行中的异版本服务及无法核实的套接字。
- 在工程根目录执行 `go test -race -count=1 ./...` 和 `python3 -B .verify/recovery.py` 复验。跨版本脚本需要下节矩阵所列的全部旧版 Mac 归档。版本与校验值见 .verify/recovery.py 的 PREVIOUS。

## 兼容范围

| 主机与客户端 | 独立 serve | 自动共享 auto | 常驻 http |
|---|---|---|---|
| Intel Mac，Codex CLI 0.172.0 app-server | 读取、模拟单次同意与拒绝、重连 | 同左，另测空闲回收 | 同左，使用临时 CA 的 HTTPS |
| Debian 12 amd64 容器，Claude Code 2.1.356 无交互 | 读取、无批准时拒绝、持久授权后重连执行、撤权重连后拒绝 | 同左，另测空闲回收 | 同左，测试容器内回环 HTTP |
| Mac 上 Codex 与容器内 Claude Code | 分别启动 | 不跨容器发现 | 不同身份共享 HTTPS 服务，添加、读取、移除和再次拒绝 |
| Windows amd64 | 仅构建 | 未提供 | 仅构建 |

两款客户端均使用真实 MCP 通道和虚构数据。Codex 的表单应答由测试程序生成。Claude Code 的协议测试使用本地模拟模型响应，授权来自独立测试管理员对临时连接的单独操作，随后撤销。未验证真人点击、Claude 的交互表单或生产账号。未验证体系结构和其他客户端版本不列入支持范围。

- 默认独立运行，自动共享须明确启用。三列和四列 HTTP 身份可读全部已启用目标。五列 reader 按稳定 ID 授权，限同一信任组使用。权限上限、显式只读、按连接授权及 Redis ACL 仍有效。
- macOS 临时钥匙串和 Linux Secret Service 在隔离环境验证。无桌面时优先使用受控环境引用。Windows 文件权限、SQLite 路径和 Credential Manager 需实机验证。
- 本轮升级回退覆盖 0.3.0、1.0.0-rc.1、1.0.0-rc.2、1.0.0-rc.3、1.0.0-rc.4、1.0.0-rc.5、1.0.0-rc.6、1.0.0、1.0.1、1.0.2、1.1.0、1.1.1、1.1.2、1.2.0、1.2.1、1.2.2、1.2.3、1.2.4、1.2.5、当前版本和虚构的旧格式数据库。配置回退不会恢复已删除的外部凭据或改写 Redis 数据。卸载和数据清理见 [双语快速开始](QUICKSTART.md)。
- 采用 Go 1.26.12 构建。发行包内的 third-party/inventory.json 列出该二进制实际链接的 Go 模块、版本、校验值和授权文件名，目录中附原文。许可证字段为初步归类，有附加条款时以原文为准。特别关注 Go MCP SDK 的 MIT 与 Apache-2.0 过渡，以及 modernc 所附第三方说明。系统库和运行环境不作为随包模块分发。
- [安全问题处理](SECURITY.md) 与 [贡献说明](CONTRIBUTING.md) 适用于本地候选评估。制品清单为 dist/SHA256SUMS-1.3.0，旧包校验文件独立保留。

## 名称与社区来源

[公开作品列表](https://i2kai.com/showcase/) 已有同名 Redis 桌面工具。本项目是独立的 MCP 服务，与该桌面工具和 Redis 官方均无隶属关系。分发前应结合 [Redis 商标政策](https://redis.io/legal/trademark-policy/) 复核使用方式。检索结果不构成名称可用性结论。

以下是原设计记录中的参考项目，供核对思路来源。实际依赖以二进制清单为准。

| 设计问题 | 参考 |
|---|---|
| 多实例与逻辑库、连接描述 | [Switchboard](https://github.com/hexiaowu/redis-switchboard-mcp)、[atengk](https://github.com/atengk/mcp-server-redis) |
| 精简工具与传输方式 | [Upstash](https://github.com/upstash/redis-mcp)、[Redis MCP](https://github.com/redis/mcp-redis) |
| 连接预算、服务发现与回收 | [DBHub](https://github.com/bytebase/dbhub)、[Jafar](https://github.com/btraceio/jafar/blob/main/doc/mcp/Daemon.md) |
| 客户端与协议 | [Codex](https://developers.openai.com/codex/mcp/)、[Claude Code](https://code.claude.com/docs/en/mcp)、[MCP elicitation](https://modelcontextprotocol.io/specification/2025-11-25/client/elicitation)、[Skills](https://github.com/modelcontextprotocol/ext-skills) |
