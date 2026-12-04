package web

import (
	"encoding/json"
	"net/http"
)

// 登录校验回调。
//
// frp 的令牌是整台 frps 共用的，本身没有「按设备撤销」这回事。设备各自
// 有了独立的 frp 用户之后，撤销一台就只是把它那一个作废——但作废要有人
// 认账。frps 在客户端登录和建代理时会回调这里，由面板回答这台还认不认。
//
// 这个端点只听回环：frps 与面板同进程，走外部 HTTP 插件的协议是为了
// 拿一个能连的地址，不是为了对外提供服务。

// frpPluginRequest 是 frps 发来的回调。
type frpPluginRequest struct {
	Op      string          `json:"op"`
	Content json.RawMessage `json:"content"`
}

// frpPluginResponse 是给 frps 的回答。
type frpPluginResponse struct {
	Reject       bool   `json:"reject"`
	RejectReason string `json:"reject_reason,omitempty"`
	Unchange     bool   `json:"unchange"`
}

// frpLoginContent 是 Login 回调里的内容，只需要用户字段。
type frpLoginContent struct {
	User string `json:"user"`
}

// frpNewProxyContent 是 NewProxy 回调里的内容。
type frpNewProxyContent struct {
	User struct {
		User string `json:"user"`
	} `json:"user"`
}

// handleFrpPlugin 处理 frps 的登录与建代理回调。
func (s *Server) handleFrpPlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只接受 POST", http.StatusMethodNotAllowed)

		return
	}

	var req frpPluginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "请求格式不对", http.StatusBadRequest)

		return
	}

	// 默认放行：面板这边的判断只用来拒绝明确失效的身份，
	// 不能因为查库出错就把所有人的连接掐了。
	resp := frpPluginResponse{Unchange: true}

	switch req.Op {
	case "Login":
		var c frpLoginContent
		if err := json.Unmarshal(req.Content, &c); err == nil && c.User != "" {
			s.applyFrpUserVerdict(r, c.User, &resp)
		}

	case "NewProxy":
		var c frpNewProxyContent
		if err := json.Unmarshal(req.Content, &c); err == nil && c.User.User != "" {
			s.applyFrpUserVerdict(r, c.User.User, &resp)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// applyFrpUserVerdict 判断某个 frp 用户还能不能用，写入应答。
func (s *Server) applyFrpUserVerdict(r *http.Request, frpUser string, resp *frpPluginResponse) {
	if s.devices == nil {
		return
	}

	ok, err := s.devices.FrpUserActive(r.Context(), frpUser)
	if err != nil {
		s.log.Warn("校验 frp 用户失败，放行", "user", frpUser, "err", err)

		return
	}

	if ok {
		return
	}

	// 查库说没有：要么设备被撤销了，要么根本不是这里发出去的。
	resp.Reject = true
	resp.RejectReason = "这台设备的身份已失效，重新添加后再连"
	resp.Unchange = false

	s.log.Info("拒绝已失效的 frp 用户登录", "user", frpUser, "remote", r.RemoteAddr)
}
