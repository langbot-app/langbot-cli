package i18n

func init() {
	for key, value := range map[string]string{
		"Connect this machine to Core in the browser": "通过浏览器将本机连接到 Core",
		"Open this link to verify the code. Connecting enables supported programs on this machine, including future installations.": "请打开以下链接并核对确认码。连接后将自动启用本机支持的程序，包括以后安装的程序。",
		"Verification code: %s\n": "确认码：%s\n",
		"Login service unavailable. Staying connected in the foreground.":     "登录自启服务不可用，改为在前台保持连接。",
		"Machine name shown in Core (default: hostname)":                      "Core 显示的执行机名称，默认使用主机名",
		"Show the verification link without opening a browser":                "显示确认链接，不自动打开浏览器",
		"Run here without installing a login service":                         "前台运行，不安装登录自启服务",
		"Pair this machine with Core and stay connected in the foreground":    "将本机与 Core 配对并保持前台连接",
		"Reconnect a paired machine in the foreground":                        "在前台重新连接已配对的执行机",
		"Show this profile's local programs and approvals without connecting": "查看此配置下的本机程序与授权，无需连接",
		"Forget this local connection. Revoke the device separately in Core":  "删除本机的连接配置。请另在 Core 中撤销配对",
		"Use the single-use command from the Runtimes page. Review the detected executables before granting access. Press Enter to connect without approvals. In scripts, use --code-stdin and optionally --approve. This process stays in the foreground.": "使用运行时页面提供的一次性命令。授权前请核对本机程序路径，直接回车可仅配对。脚本可用 --code-stdin 读取配对码，按需用 --approve 指定授权程序。连接将保持在前台。",
		"Private local pairing profile":                                                                                         "本机私有配对配置名称",
		"One-time pairing code from Core":                                                                                       "Core 生成的一次性配对码",
		"Read the one-time pairing code from stdin":                                                                             "从标准输入读取一次性配对码",
		"Approve these detected program IDs, separated by commas":                                                               "批准已检测到的程序，多个 ID 用英文逗号分隔",
		"Disconnect and delete the local credential. Keep the working files":                                                    "断开连接并删除本机凭据，保留工作文件",
		"Connected to Core as %s. Press Ctrl+C to disconnect.\n":                                                                "已作为 %s 连接 Core。按 Ctrl+C 断开。\n",
		"No supported program detected. Pairing without approvals.":                                                             "未检测到支持的程序。本次仅配对。",
		"Approved programs run as this OS account. Enter the IDs to approve, separated by commas. Press Enter to approve none.": "获准程序将使用当前系统账号运行。请输入要批准的程序 ID，多个 ID 用英文逗号分隔。直接回车仅配对。",
	} {
		chinese[key] = value
		english[value] = key
	}
}
