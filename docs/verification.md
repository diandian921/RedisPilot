# 测试与打包

[中文首页](../README.zh-CN.md) · [English](../README.md) · [兼容矩阵](../CANDIDATE.md)

## 开发测试

在源码根目录执行。Go 测试需要本机 Redis，使用临时目录和合成数据。

```sh
go vet ./...
go test -race -count=1 -timeout=150s ./...
python3 -B .verify/quality_test.py
python3 -B tests/answers_test.py
```

## 分发验证

本地完整验收需要 staticcheck v0.8.2 和 govulncheck v1.11.0，也可设置 STATICCHECK、GOVULNCHECK 指向独立工具目录。每个验收目录只允许一个运行中的 accept.sh。中断后先确认进程和容器已退出，再清理遗留的空锁目录。

公开 CI 用临时 GOBIN 验证安装入口。新增静态分析任务覆盖 Staticcheck 及六个目标的 govulncheck。发布工作流复用 CI，在 macOS 构建含钥匙串支持的两个 Mac 包和四个 Linux、Windows 包，再按 Go 构建信息核对目标、cgo 和依赖。分支手动运行仅上传构建产物。匹配版本的 v 标签才可生成 GitHub 草稿，公开发布需人工决定。历史包、个人客户端和钥匙串验收只在隔离的本地环境运行。

## macOS 发行包

从 1.2.6 起，.verify/macos.py 为 amd64 和 arm64 统一设置 macOS 15.0 部署目标。macOS 的公开 CI 构建两个架构，并用 otool 检查 LC_BUILD_VERSION 中的平台和 minos。打包时执行相同检查，归档审计再读取包内可执行文件。缺失、重复、平台错误或版本偏差均阻止通过。SDK 版本可以更高。该目标仅适用于发行包，源码安装取决于用户的工具链。最低系统版本及各架构的实际兼容性仍需实机验证。

## 公开 CI

在 macOS 和 Linux 执行 PYTHON=python3.12 sh .verify/public.sh。包括格式、模块、vet、Go 竞态、Python 反例、版本一致性及隔离安装检查。GitHub Actions 另有 Windows 原生构建、临时目录 SQLite 和随机凭据读写任务。已配置任务不代表对应平台已实测通过。公开 CI 不需要历史包、用户凭据、客户端或付费模型。

## 1.0 自动验收

完整验收还需要 .verify/recovery.py 中 PREVIOUS 列出的所有历史 Mac 构建包和指定布局的测试容器。请将历史包按原文件名放在 dist 目录。源码包不包含这些文件。首次克隆请先运行上方的开发测试。

在 Intel Mac 工程根目录运行下列命令。需要 Go 1.26.12、Python 3.11 以上、govulncheck、Redis、Codex、Docker、OpenSSL、Homebrew 和下述跨端环境。默认使用 python3.12 和 PATH 下的 govulncheck，可通过 PYTHON、GOVULNCHECK 指定路径。使用隔离临时钥匙串和测试容器。安装和验证仅限临时目录，工程 bin 和 dist 会生成本地候选制品。

```sh
sh .verify/accept.sh
```

每次生成独立的 dist/acceptance.* 目录。只有命令退出码为零且本次目录含 PASS 文件，才表示完整通过。coverage/PASS 仅代表覆盖率和 Go 场景通过。日志可能包含临时本机路径，分享前请脱敏。只复验质量门槛时执行以下命令，输出目录必须尚不存在。

```sh
python3.12 -B .verify/quality_test.py
python3.12 -B .verify/quality.py dist/coverage-$(date +%s)
```

- 默认与 keychaintest 两轮 Go 竞态测试的语句覆盖率各至少 85%。同一源码和标签下，将后者与安装、自动共享、Codex 三模式的独立进程计数按代码块取并集，至少 90%。不合并 Linux、Windows、Claude 或其他构建。任何测试跳过、缺少必需场景、计数为空或块位置与语句数不一致都阻断验收。
- 合并后按文件分别要求 95%。范围包括 session.go、diagnosis/checks.go、config.go、core.go、pools.go、keychain_darwin.go、permissions_unix.go、http.go、server.go、mutation.go、compare.go 和 skill.go，以及 internal 下的 scope.go、limit.go、guard.go 和 expiry.go。Skill 注册和安装、授权、凭据轮换、写前检查、实际写入、连接记录增改删等关键函数也分别要求 95%。按原始语句数比较。扫描前的独立实例模式检查也单独要求 95%，并核对七类拒扫场景的 21 项子测试。精确清单见 .verify/gates.json。metrics.csv 列出分子、分母和阈值，coverage.html 标出未命中代码。
- 校验授权、审批绑定、撤权、并发写入、作用域和 ACL、连接身份、凭据补偿及私有存储时还要求对应测试通过。跨端 Claude 撤权以实际工具拒绝和原值保留为准。语句命中不衡量所有条件组合。

## 自主加载复验

可选的真实模型验证会消耗两端模型额度，不由常规验收静默启动。要求本机 Codex 和 cc 内 Claude Code 已登录。使用临时项目级 Skill、临时套接字 Redis 与只读 MCP，关闭重复发布。Codex 以独立 stdio 接入，Claude Code 经临时 HTTPS 服务访问。命令从工程根目录运行，依赖已构建的 bin/redispilot。

```sh
python3.12 -B .verify/live_skill.py both
python3.12 -B .verify/live_skill.py both credentials
python3.12 -B .verify/live_skill.py codex multi
python3.12 -B .verify/live_skill.py both mixed
```

第一组检查实际加载、精确键和字段访问、随机值与凭据建议。第二组只允许查询登记清单。判定基于结构化事实和候选答复，无法证明任意自由文本建议都安全。模型生成具有随机性，单次通过仅证明该环境和该轮任务。项目级安装的验证不能证明纯 MCP 原生扩展会自动触发。

### 多连接查键验收

`python3.12 -B .verify/live_skill.py codex multi` 会消耗模型额度。也可将 `codex` 换为 `claude` 或 `both`。脚本在临时 Redis 上登记五个不同 DB 和前缀的只读连接，每轮随机生成探针后缀。请求要求逐个检查，不提示加载 Skill、指定工具或限制清单调用次数。

`multi` 保留五个键均未命中的基线。`mixed` 使用另一台临时 Redis 登记其中一个连接，登记成功后关闭该实例。其余四条连接随机选择两条写入合成字符串，其中一个为空串，另两条不写入。模型只知道键名规则和输出格式，不知道结果分配。模型调用仍限于只读元数据检查。

| 实际检查结果 | 答复中的 `exists` |
| --- | --- |
| 两个键存在，包括长度为 0 的字符串 | `true` |
| 两个键返回 `type=none` | `false` |
| 指定故障连接返回连接失败 | `null` |

仅在故障目标的独立检查确实返回连接错误时接受 `null`。漏调、没有收到结果、其他目标失败或权限拒绝均判失败。按连接逐项核对，命中总数相同也不能互换。

验收按事件顺序核对完整指南、一次清单、五次独立的元数据检查和最终 JSON。各检查可并发，但必须在清单返回后开始，全部结束后才能汇总。停在清单、重复调用、错查目标或将未检查的键报告为未命中均判失败。离线回归使用相同判定逻辑，不需要登录。临时场景不验证已部署客户端的权限配置。

## 分项复验

在 Intel Mac 上从工程根目录执行。候选包位于 dist，包含二进制、说明、插件和 Skill。脚本不发布制品。Windows 仅交叉构建，尚未实机确认 ACL、SQLite 路径与 Credential Manager，Windows 不提供本机自动共享。

```sh
sh .verify/package.sh
python3 -B .verify/audit_candidate.py
python3 -B .verify/quickstart.py
python3 -B .verify/upgrade.py
python3 -B .verify/recovery.py
python3 -B .verify/codex_matrix.py
python3 -B .verify/shared_smoke.py
python3 .verify/auto_smoke.py
python3 .verify/setup_smoke.py
RP_TEST_SETUP=1 python3 .verify/codex_smoke.py
python3 .verify/brew_smoke.py
sh .verify/linux_smoke.sh
```

upgrade.py 与 recovery.py 核对 dist 中保留的 0.3.0、1.0.0-rc.1、1.0.0-rc.2、1.0.0-rc.3、1.0.0-rc.4、1.0.0-rc.5、1.0.0-rc.6、1.0.0、1.0.1 和 1.0.2 Intel Mac 候选包哈希。可以通过 RP_TEST_PREVIOUS 指向同一 0.3.0 归档。脚本使用临时目录，验证升级回退、迁移进程中断、旧版意外停止、重新握手与空闲退出。

自动共享脚本使用临时后台并主动模拟崩溃。配置脚本验证同版本不同安装路径间切换及回退，真实跨版本测试见 upgrade.py。Homebrew 测试复制本机 brew 到临时前缀，通过本地 tap 安装。Linux 测试沿用上述 Docker 环境，需可安装 Debian 的 Redis、D-Bus 与 GNOME Keyring 包。所有测试只用虚构数据。

仅在隔离 Windows 测试账户下可用 `go test -tags keychaintest -run '^TestWindowsCredentialManager$' ./internal/app` 进行凭据写入、读取和删除验证。该用例使用随机记录并清理。Windows 数据目录、数据库及 HTTP 身份文件的 ACL 仅允许当前用户、SYSTEM 和本机管理员访问。未实机验收前不要用于业务凭据。

## 1.0.1 读取回归

在仓库根目录运行 `go test -race -count=1 -run 'Test(TextBoundaries|MixedPages|StreamRecovery|ReadModes|RegistryCapacity|ReadPageLimits|StreamLimitHeader)$' ./...`。这些测试使用独立 Redis 和临时清单。完整质量检查要求默认与 keychaintest 两轮都执行这些用例。

检查 2、3、4 字节字符的所有跨页位置以及二进制还原。混合数据必须保留正常项并报告跳过数。Stream 连续写入小记录、66,000 字节记录及后续记录，检查前后 ID、遗漏计数与游标终止。另测字段名模式、批量预算、越权拒绝、脱敏、严格退出码和 32 条连接满额时的重名判断。

## 1.1.0 行为门槛

.verify/gates.json 保存要求的行为标识和关键子场景。Go 源码中的 gate:file、gate:function、gate:test 标注将标识绑定到当前文件、函数和用例。测试文件和函数改名时保留标识，缺失、重复、错位或测试未通过会阻断验收。测试记录按包名和测试名联合核对。两个入口均实际运行，再校验各轮覆盖块完全一致。

对两个独立 DB 检查有效 JSON、无效内容、永久键、缺失键、类型不符、超长内容和无效二进制。反例还包括 inspect 身份申请内容校验、批量查询中途被拒、Redis ACL 禁止 GETRANGE 和受限身份误传写删配置。Skill 验收覆盖 RC5 和 1.0.2 的原件以及自定义修改保护。

## 1.1.1

回归 Redis 7.2 超大 Hash、Set、SCAN、旧版字段名回退、游标模式绑定、中文分片和二进制快照，覆盖 70,000 字节、128 KiB 临界值和超过 1 MiB 拒绝。

## 1.1.2

验证同时间戳换令牌、角色与授权更新、旧会话失效、未变更身份、文件异常拒绝和审计脱敏。

## 1.2.0

补测 7 元素窗口和第 17 个预读项越界，核对分页总数、连接复用、跳过计数及末项可达。身份文件读取失败重试一次，连续失败时拒绝旧凭据并保留限流。临时注册的普通工具及受限工具均须自动出现在对应审计范围内。未知动作和无效授权不得放行。

16 个目标并发上限为 4。验证顺序、限流、取消、部分拒绝、不重试、嵌套事务、缺表和数据库已关闭时拒绝写入。

## 1.2.1

本地完整验收与公开 CI 都运行 tests/skill_events_test.py，使用合成事件检查参考页缺失、并发抢跑和重复清单。模型调用会消耗额度，仅在本机打包后按需运行 python3.12 -B .verify/live_skill.py both 和 python3.12 -B .verify/live_skill.py both credentials。只使用临时 Redis 和合成样本。客户端需要已有登录。工具调用前须收到完整指南和对应参考页，清单只取一次。失败保留类别和事件序号，不能把离线重放算作真实模型通过。

## 1.2.2

若旧库迁移生成了小写 32 位十六进制 ID，按原样授权。回退到只支持带连字符 UUID 的版本前，用目标版本在隔离目录运行 doctor -clients 检查身份文件。若未通过，请使用回退版本兼容且已经核准的身份配置，不要改写 ID 或放宽访问范围。

对 SCAN、SSCAN、HSCAN 和 LRANGE 注入首字节超时，交叉验证 GETRANGE 对照。投影读取测试在逐字节截断和丢弃超长正文时注入超时与断线。验证真实字节上限和列表续页。legacy-upgrade、legacy-grants 和 readers_test.py 同时约束注册库、权限解析与只读计划。1.2.0 的原版和补漏版归档各有独立校验值，1.2.1 按单一校验值核验。
