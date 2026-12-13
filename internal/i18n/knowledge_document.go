package i18n

func init() {
	for key, value := range map[string]string{
		"Manage versioned Markdown in a knowledge base":                                   "管理知识库中的 Markdown 文档及其版本",
		"Read the latest Markdown and version":                                            "读取最新 Markdown 正文和版本号",
		"List document revisions, newest first":                                           "按时间倒序列出文档版本",
		"Read one historical Markdown revision":                                           "读取指定历史版本的 Markdown 正文",
		"Create and index a Markdown document":                                            "创建 Markdown 文档并建立索引",
		"Replace one unique text match in the current revision":                           "替换当前版本中唯一匹配的文本",
		"Replace the complete Markdown and publish a revision":                            "替换 Markdown 全文并发布新版本",
		"Publish a historical revision as a new version":                                  "将历史版本恢复为新版本",
		"Markdown document name":                                                          "Markdown 文档名称",
		"Current version returned by kb document get":                                     "kb document get 返回的当前版本号",
		"JSON/YAML with old_text and new_text. Use - for stdin":                           "包含 old_text 和 new_text 的 JSON/YAML 文件，使用 - 从 stdin 读取",
		"UTF-8 Markdown file. Use - for stdin":                                            "UTF-8 Markdown 文件，使用 - 从 stdin 读取",
		"Unexpected revision receipt. Check document history before retrying":             "写入结果与预期版本不符，请先检查文档历史再决定是否重试",
		"Provide a Markdown document name with --name":                                    "请用 --name 指定 Markdown 文档名称",
		"Provide a positive --expected-version from kb document get":                      "请用 --expected-version 指定 kb document get 返回的正整数版本号",
		"Markdown must be UTF-8 without NUL characters":                                   "Markdown 必须为 UTF-8 编码，且不能包含 NUL 字符",
		"Provide only old_text and new_text as distinct strings with nonblank old_text":   "只提供 old_text 和 new_text 两个不同的字符串，old_text 不能为空白",
		"Invalid knowledge document response":                                             "知识库文档响应无效",
		"Read the latest document and check the version and unique match before retrying": "请先重读最新文档，确认版本号和原文唯一匹配后再重试",
		"old_text must match exactly once":                                                "old_text 必须在原文中恰好匹配一处",
		"This Core version does not support the requested knowledge document operation":   "此 Core 版本不支持请求的知识库文档操作",
	} {
		chinese[key] = value
		if _, exists := english[value]; !exists {
			english[value] = key
		}
	}
}
