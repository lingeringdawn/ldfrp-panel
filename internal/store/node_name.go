package store

import "strings"

// MaxNodeNameLen 是节点名的长度上限（按字符数，不是字节数）。
//
// 节点名会出现在用户建隧道的下拉里，太长会把选择框撑坏。
const MaxNodeNameLen = 32

// CleanNodeName 清洗用户填的节点名。
//
// 去掉首尾空白和控制字符（含换行、回车、制表符）。控制字符不只是显示问题：
// 名字会被拼进 systemd 的 unit 文件（安装脚本的 --name），
// 一个换行就能往 unit 里插一条 ExecStartPre。
//
// 超长按字符截断，避免把多字节字符截成半个。
// 清洗后可能为空（比如名字全是空格），调用方应当回退到默认名。
func CleanNodeName(v string) string {
	v = strings.TrimSpace(v)

	v = strings.Map(func(r rune) rune {
		// 控制字符（含 \n \r \t）和 DEL 都丢掉
		if r < 0x20 || r == 0x7f {
			return -1
		}

		return r
	}, v)

	if runes := []rune(v); len(runes) > MaxNodeNameLen {
		v = string(runes[:MaxNodeNameLen])
	}

	return strings.TrimSpace(v)
}
