package i18n

func init() {
	for key, value := range map[string]string{
		"When email delivery needs manual handoff, an interactive terminal displays the invitation link once. For scripts, use --link-stdout --yes when creating the invitation.": "邮件未配置或投递失败时，交互终端会显示一次邀请链接。在脚本中，请在创建邀请时使用 --link-stdout --yes 接收链接。",
		"Print only the newly created invitation link to stdout (requires --yes)":                                                                                                 "仅向标准输出打印本次创建的邀请链接（需要 --yes）",
		"--link-stdout requires --yes and cannot be combined with --output":                                                                                                       "--link-stdout 需要 --yes，且不能与 --output 一起使用",
		"The invitation link is unavailable. Check the invitation list before creating another invitation.":                                                                       "无法取得本次邀请链接。请先查看邀请列表，再决定是否重新创建。",
		"Could not write the invitation link. Check the invitation list before creating another invitation.":                                                                      "无法输出邀请链接。请先查看邀请列表，再决定是否重新创建。",
		"Share this one-time link privately with the recipient.":                                                                                                                  "请将以下一次性链接私下交给受邀人。",

		"Warning: CLI could not connect automatically; check the local API configuration, then run %s": "警告：CLI 未能自动连接；请检查本地 API 配置，然后执行 %s",
		"Local API key configured; restart to activate: %s":                                            "本地 API Key 已配置，重启后生效：%s",
		"CLI connected to this instance: %s":                                                           "命令行已连接本实例：%s",
		"Local context changed during authentication":                                                  "鉴权期间本地 context 已发生变化",
		"Unable to configure local API authentication":                                                 "无法配置本地 API 鉴权",
		"Local API credential unavailable; run lbctl restart":                                          "本地 API 凭据不可用；请运行 lbctl restart",
		"Automatic API authentication requires Core v4.10.11 or newer; skipped":                        "自动 API 鉴权需要 Core v4.10.11 或更新版本；已跳过",
		"Local API key configured; run lbctl restart to activate it":                                   "本地 API Key 已配置，重启后生效：lbctl restart",
		"Local context endpoint differs from deployment":                                               "本地 context 的地址与部署实例不一致",
		"No API key configured":                                                                        "未配置 API Key",
		"Reuse the existing installation options or use lbctl upgrade":                                 "请沿用现有安装参数，或使用 lbctl upgrade 升级",
		"Unable to repair local deployment":                                                            "无法修复本地部署",
		"Print the selected API key explicitly":                                                        "主动查看所选实例的 API Key",
		"Printing an API key requires --yes":                                                           "查看 API Key 需要指定 --yes",
		"Confirm printing the API key":                                                                 "确认打印 API Key",
		"Print only the newly created API key to stdout (requires --yes)":                              "仅将新创建的 API Key 输出到标准输出，需要 --yes",
		"Core returns the new key once. To capture it at creation, use --key-stdout --yes.":            "Core 只在创建时返回一次新密钥。如需接收，请在创建时指定 --key-stdout --yes。",
		"--key-stdout requires --yes and cannot be combined with --output":                             "--key-stdout 需要 --yes，且不能与 --output 一起使用",
		"The new API key is unavailable. Check the key list before creating another key.":              "无法取得新创建的 API Key。请先查看密钥列表，再决定是否重新创建。",
		"Could not write the newly created API key. Check the key list before creating another key.":   "无法输出新创建的 API Key。请先查看密钥列表，再决定是否重新创建。",
		"CLI connected to this instance: use lbctl bot list directly":                                  "命令行已连接本实例：可直接使用 lbctl bot list 等命令",

		"This Core does not provide the member Workspace directory":             "当前 Core 不提供成员可访问的工作区列表",
		"Invalid member Workspace directory response":                           "成员工作区列表的响应格式无效",
		"workspace list uses the member session and cannot use --api-key-stdin": "workspace list 使用成员会话，不能同时使用 --api-key-stdin",
		"List Workspace names and IDs available to the signed-in member":        "列出当前登录成员可访问的工作区名称及 ID",
		"Workspaces": "工作区",
	} {
		chinese[key] = value
		if _, exists := english[value]; !exists {
			english[value] = key
		}
	}
}
