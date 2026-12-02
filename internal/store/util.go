package store

import (
	"crypto/rand"
	"database/sql"
	"math/big"
	"time"
)

// ErrNotFound 表示查询没有命中记录。
//
// 直接透出 sql.ErrNoRows，调用方用 errors.Is 判断即可。
var ErrNotFound = sql.ErrNoRows

// randomInt 返回 [0, n) 的密码学随机数。
func randomInt(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic("生成随机数失败：" + err.Error())
	}

	return int(v.Int64())
}

// freshWithin 判断一个「YYYY-MM-DD HH:MM:SS」时间戳是否在最近 seconds 秒内。
//
// 解析失败按「不新鲜」处理，宁可显示离线也不要误报在线。
func freshWithin(stamp string, seconds int) bool {
	t, err := time.Parse("2006-01-02 15:04:05", stamp)
	if err != nil {
		return false
	}

	return time.Since(t.UTC()) <= time.Duration(seconds)*time.Second
}

// ParseTime 解析库里统一的时间格式。
func ParseTime(v string) (time.Time, error) {
	return time.Parse("2006-01-02 15:04:05", v)
}
