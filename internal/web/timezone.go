package web

import (
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
	"github.com/lingeringdawn/ldfrp-panel/internal/view"
)

// 时区处理。
//
// 时间在数据库里一律存 UTC（store.Now），这是对的：服务器可能在世界任何
// 地方，用本地时间存会在夏令时或搬家后出现空洞和重复。
//
// 但显示给人看的时候必须是用户所在时区。默认取浏览器/系统常见的中文时区，
// 管理员可以在「设置」里改。
//
// 之前的问题：自检的「检查于」直接用 time.Now().Format()，
// 拿到的是服务器本地时间；日本机器跑 UTC，界面上就显示成 04:13，
// 而管理员在北京看到的是 12:13——差了八小时，排查时会误判「这数据是旧的」。

// timezoneSettingKey 是设置里的键名。
const timezoneSettingKey = "site.timezone"




// 常用时区，给设置页的下拉框用。
//
// 不铺全部 IANA 列表：这里的目标场景是自建穿透面板，
// 一个下拉塞 400 个城市只会让人找不到自己在哪。
var commonTimezones = []struct {
	Value string
	Label string
}{
	{"Asia/Shanghai", "中国标准时间（UTC+8）"},
	{"Asia/Hong_Kong", "香港（UTC+8）"},
	{"Asia/Taipei", "台北（UTC+8）"},
	{"Asia/Tokyo", "日本（UTC+9）"},
	{"Asia/Seoul", "韩国（UTC+9）"},
	{"Asia/Singapore", "新加坡（UTC+8）"},
	{"Asia/Kolkata", "印度（UTC+5:30）"},
	{"Europe/London", "伦敦（UTC+0/+1）"},
	{"Europe/Berlin", "柏林（UTC+1/+2）"},
	{"America/New_York", "纽约（UTC-5/-4）"},
	{"America/Los_Angeles", "洛杉矶（UTC-8/-7）"},
	{"UTC", "协调世界时（UTC+0）"},
}

// timezoneOptions 返回下拉框选项，并确保当前值在列表里
// （管理员可能手填了一个不在预设里的时区）。
func timezoneOptions(current string) []struct {
	Value    string
	Label    string
	Selected bool
} {
	out := make([]struct {
		Value    string
		Label    string
		Selected bool
	}, 0, len(commonTimezones)+1)

	found := false

	for _, tz := range commonTimezones {
		sel := tz.Value == current
		if sel {
			found = true
		}

		out = append(out, struct {
			Value    string
			Label    string
			Selected bool
		}{tz.Value, tz.Label, sel})
	}

	if !found && current != "" {
		out = append(out, struct {
			Value    string
			Label    string
			Selected bool
		}{current, current + "（自定义）", true})
	}

	return out
}

// timezone 返回当前配置的显示时区。
func (s *Server) timezone() *time.Location {
	return view.Timezone(s.settings.Get(timezoneSettingKey))
}

// localTime 把一个 UTC 时间点转成配置的时区。
func (s *Server) localTime(t time.Time) time.Time {
	return t.In(s.timezone())
}

// formatLocal 按配置时区格式化时间点。
func (s *Server) formatLocal(t time.Time, layout string) string {
	return s.localTime(t).Format(layout)
}

// formatLocalStamp 把数据库里的 UTC 时间字符串转成配置时区显示。
//
// 数据库里是 "2006-01-02 15:04:05" 的 UTC 文本（见 store.Now），
// 直接贴给用户看就是服务器时间，会和管理员的表差好几个小时。
func (s *Server) formatLocalStamp(v string, layout string) string {
	if v == "" {
		return ""
	}

	t, err := store.ParseTime(v)
	if err != nil {
		return v
	}

	return s.formatLocal(t, layout)
}

// nowLocal 返回当前时间在配置时区下的表示。
func (s *Server) nowLocal() time.Time {
	return time.Now().In(s.timezone())
}