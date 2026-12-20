# 贡献说明 / Contributing

普通问题可通过 GitHub Issues 提交脱敏复现步骤和测试结果。安全问题请参阅 [SECURITY.md](SECURITY.md)。提交代码前请先核实原创性、依赖来源和贡献权限。项目许可证和贡献授权条款尚未确定，暂不公开征集或分发补丁。

开发时保持默认只读，使用临时目录和独立 Redis。行为修改须补拒绝路径和回归测试。执行 gofmt、go vet 和 go test -race，并记录 Go、操作系统、Redis、MCP 客户端版本以及未测组合。禁止提交凭据、用户配置、业务样本或机器专有路径。发布前复核第三方许可、名称、反馈渠道、制品校验和发布批准。

Use GitHub Issues for sanitized, non-sensitive bug reports. See SECURITY.md for private reporting. Keep fixtures disposable, protect read-only defaults, and include regression tests for denied actions. Public contributions and distribution await licensing and authorization decisions.
