package view

import (
	"sync"
	"time"

	// 内嵌时区数据库。
	//
	// 不能指望系统一定有 /usr/share/zoneinfo：Windows 没有，
	// 精简过的容器镜像也常常没有。缺了它 time.LoadLocation 会失败，
	// 界面上的时间就一律退回 UTC——服务器在日本时就是差八小时。
	_ "time/tzdata"
)

// 显示时区。
//
// 数据库里存的一律是 UTC，界面按这里的时区显示。
// 不用 time.Local：它跟随服务器环境，服务器时区与管理员所在地不同时，
// 显示的时间会产生偏差。

// DefaultTimezone 是设置缺失或写错时的兜底时区。
const DefaultTimezone = "UTC"

// zones 缓存已经解析过的时区。
//
// time.LoadLocation 每次都要读 tzdata，渲染一页会调用好几次，
// 缓存下来能省掉重复的文件访问。
var zones = struct {
	mu    sync.RWMutex
	cache map[string]*time.Location
}{
	cache: make(map[string]*time.Location),
}

// Timezone 把时区名解析成 *time.Location，失败时退回默认时区。
func Timezone(name string) *time.Location {
	if name == "" {
		name = DefaultTimezone
	}

	zones.mu.RLock()
	loc, ok := zones.cache[name]
	zones.mu.RUnlock()

	if ok {
		return loc
	}

	loc, err := time.LoadLocation(name)
	if err != nil || loc == nil {
		// 配错了不能让整页崩：退回默认时区，页面照常显示
		loc, err = time.LoadLocation(DefaultTimezone)
		if err != nil {
			loc = time.UTC
		}
	}

	zones.mu.Lock()
	zones.cache[name] = loc
	zones.mu.Unlock()

	return loc
}
