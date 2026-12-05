package store

import (
	"context"
	"testing"
)

// 空闲隧道不该重复写基准；但 frps 重启后累计归零时必须写，
// 否则基准卡在旧值上，之后真实的流量全被当成负增量丢掉。
func TestTrafficRecorderSkipsIdleButResetsOnDrop(t *testing.T) {
	db := openTestDB(t)

	ctx := context.Background()

	frpUser := "u1"

	if _, err := NewUsers(db).Create(ctx, &User{
		Username:     "u1",
		PasswordHash: "hash",
		GroupName:    "default",
		Status:       "active",
		FrpUser:      frpUser,
	}); err != nil {
		t.Fatal(err)
	}

	rec := NewTrafficRecorder(db)

	report := func(in, out int64) int64 {
		t.Helper()

		gotIn, gotOut, err := rec.Record(ctx, 1, []ProxyTraffic{
			{Name: "p1", FrpUser: frpUser, BytesIn: in, BytesOut: out},
		})
		if err != nil {
			t.Fatal(err)
		}

		return gotIn + gotOut
	}

	// 1. 首次上报：有流量，应写入
	if got := report(100, 200); got != 300 {
		t.Errorf("首次应记 300 字节，得到 %d", got)
	}

	// 2. 值没变：应跳过，不产生增量
	if got := report(100, 200); got != 0 {
		t.Errorf("没有新流量时增量应为 0，得到 %d", got)
	}

	// 3. 回落（frps 重启）：基准要归位。这一步增量为 0（负值被钳），
	//    但基准必须更新成 0。
	if got := report(0, 0); got != 0 {
		t.Errorf("回落时增量应为 0，得到 %d", got)
	}

	// 4. 重启之后的新流量要完整记下来——如果第 3 步没写基准，
	//    这里会因为 500-200 仍为负而被丢掉
	if got := report(0, 500); got != 500 {
		t.Errorf("重启后的新流量应记 500，得到 %d", got)
	}

	// 5. 空闲（值不变）仍然跳过
	if got := report(0, 500); got != 0 {
		t.Errorf("空闲时增量应为 0，得到 %d", got)
	}
}
