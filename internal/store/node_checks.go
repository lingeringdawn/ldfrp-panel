package store

import (
	"context"
	"encoding/json"

	"github.com/lingeringdawn/ldfrp-panel/internal/diag"
)

// SaveChecks 保存节点最近一次自检结果。
//
// 刻意只留最新一份：自检反映的是「当前这台机器什么状态」，
// 留历史没有意义，反而让人分不清哪条是现在的。
func (r *Nodes) SaveChecks(ctx context.Context, id int64, checks []diag.Check) error {
	blob, err := json.Marshal(checks)
	if err != nil {
		return err
	}

	_, err = r.db.ExecContext(ctx,
		`UPDATE nodes SET checks_json = ?, checks_at = ? WHERE id = ?`,
		string(blob), Now(), id)

	return err
}

// Checks 读出节点最近一次自检结果。
//
// 没上报过时返回 nil，调用方据此区分「没检查」和「全部通过」。
func (r *Nodes) Checks(ctx context.Context, id int64) ([]diag.Check, string) {
	var (
		blob string
		at   string
	)

	if err := r.db.QueryRowContext(ctx,
		`SELECT checks_json, checks_at FROM nodes WHERE id = ?`, id).Scan(&blob, &at); err != nil {
		return nil, ""
	}

	if blob == "" {
		return nil, at
	}

	var out []diag.Check

	if err := json.Unmarshal([]byte(blob), &out); err != nil {
		return nil, at
	}

	return out, at
}
