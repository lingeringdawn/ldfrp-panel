package web

// SetPanelCertExtraNames 配置面板证书要额外覆盖的域名来源。
func (s *Server) SetPanelCertExtraNames(fn func() []string) {
	if s.panelCerts != nil {
		s.panelCerts.extraNames = fn
	}
}

// panelCertStatus 给设置页用的证书状态。没配置时返回一个空壳，
// 模板靠 Domain 是否为空来区分。
func (s *Server) panelCertStatus() map[string]any {
	if s.panelCerts == nil {
		return map[string]any{"Domain": "", "HasCert": false}
	}

	return s.panelCerts.Status()
}
