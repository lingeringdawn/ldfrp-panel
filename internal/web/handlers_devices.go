package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// devicesPage 展示当前用户的设备。
func (s *Server) devicesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := userFrom(r)

	list, err := s.devices.ListByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("读取设备失败", "err", err)
		http.Error(w, "读取设备失败", http.StatusInternalServerError)

		return
	}

	rows := make([]map[string]any, 0, len(list))

	for _, d := range list {
		tunnels := 0

		if ts, err := s.tunnels.ListByDevice(ctx, d.ID, user.ID); err == nil {
			tunnels = len(ts)
		}

		rows = append(rows, map[string]any{
			"Device":   d,
			"Online":   d.Online(90),
			"Revoked":  d.RevokedAt != nil,
			"Tunnels":  tunnels,
			"LastSeen": humanAgo(d.LastSeenAt),
		})
	}

	d := s.newPage(w, r, "设备", "devices")
	d["Devices"] = rows
	d["Count"] = len(list)
	d["Limit"] = s.deviceLimit(r)
	pairCode := popPairCode(w, r)
	d["PairCode"] = pairCode
	d["Token"] = user.FrpUser
	d["PanelURL"] = s.publicURL(r)

	if pairCode != "" {
		base := s.publicURL(r)
		d["AgentCommand"] = fmt.Sprintf(
			"curl -fsSL %s/install-agent.sh | sh -s -- --panel=%s --pair-code=%s",
			base, base, pairCode,
		)
	}

	s.render(w, r, http.StatusOK, "devices", d)
}

// deviceLimit 取当前用户所属组的设备上限。
func (s *Server) deviceLimit(r *http.Request) int {
	user := userFrom(r)

	quota, err := s.groups.Quota(r.Context(), user.GroupName)
	if err != nil {
		return 3
	}

	return quota.DeviceLimit
}

// devicePairCreate 生成一条配对码。
//
// 码只显示一次：客户端拿它换设备 token，之后靠 token 认证。
func (s *Server) devicePairCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	count, err := s.devices.CountByUser(ctx, user.ID)
	if err != nil {
		s.log.Error("统计设备失败", "err", err)
		setFlash(w, flashErr, "服务器内部错误")

		http.Redirect(w, r, "/devices", http.StatusSeeOther)

		return
	}

	limit := s.deviceLimit(r)

	if limit >= 0 && count >= limit {
		setFlash(w, flashErr, "设备数量已达上限，请先删除不用的设备")
		http.Redirect(w, r, "/devices", http.StatusSeeOther)

		return
	}

	name := strings.TrimSpace(r.PostFormValue("name"))

	code, _, err := s.pairCodes.Create(ctx, user.ID, name)
	if err != nil {
		s.log.Error("生成配对码失败", "err", err)
		setFlash(w, flashErr, "生成失败")

		http.Redirect(w, r, "/devices", http.StatusSeeOther)

		return
	}

	setPairCode(w, code)

	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// deviceDelete 删除设备。
func (s *Server) deviceDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	dev, err := s.devices.Find(ctx, id)
	if err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	// 设备上还有隧道时先拦住：直接删会让隧道变成孤儿，
	// 用户还得去隧道页一条条解绑
	if ts, err := s.tunnels.ListByDevice(ctx, id, user.ID); err == nil && len(ts) > 0 {
		setFlash(w, flashErr, "该设备上还有隧道，请先在隧道页解绑")
		http.Redirect(w, r, "/devices", http.StatusSeeOther)

		return
	}

	if err := s.devices.Delete(ctx, id); err != nil {
		s.log.Error("删除设备失败", "err", err)
		setFlash(w, flashErr, "删除失败")
	} else {
		setFlash(w, flashOK, "设备已删除")
	}

	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// deviceRevoke 撤销设备令牌。
func (s *Server) deviceRevoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !s.verifyCSRF(r) {
		http.Error(w, "表单已过期", http.StatusForbidden)

		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)

		return
	}

	ctx := r.Context()
	user := userFrom(r)

	dev, err := s.devices.Find(ctx, id)
	if err != nil || dev.UserID != user.ID {
		http.NotFound(w, r)

		return
	}

	if err := s.devices.Revoke(ctx, id); err != nil {
		s.log.Error("撤销设备失败", "err", err)
		setFlash(w, flashErr, "操作失败")
	} else {
		setFlash(w, flashOK, "设备已撤销，下次连接会被拒绝")
	}

	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// 配对码用 cookie 传递，和部署令牌同样的做法。
const pairCodeCookie = "ldfrp_pair"

func setPairCode(w http.ResponseWriter, code string) {
	http.SetCookie(w, &http.Cookie{
		Name:     pairCodeCookie,
		Value:    code,
		Path:     "/devices",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(store.PairCodeTTL.Seconds()),
	})
}

func popPairCode(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(pairCodeCookie)
	if err != nil {
		return ""
	}

	http.SetCookie(w, &http.Cookie{
		Name:     pairCodeCookie,
		Value:    "",
		Path:     "/devices",
		HttpOnly: true,
		MaxAge:   -1,
	})

	return c.Value
}
