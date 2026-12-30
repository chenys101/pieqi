package lark

import (
	"time"
)

// ConnectionStatus 是一台飞书机器人实例的运行态快照（供渠道健康 API 使用）。
type ConnectionStatus struct {
	Mode            string      `json:"mode"`   // longconn / webhook
	Status          string      `json:"status"` // connected / connecting / disconnected
	Connected       bool        `json:"connected"`
	Reconnects      []time.Time `json:"reconnects,omitempty"`
	LastReconnectAt *time.Time  `json:"last_reconnect_at,omitempty"`
	LastError       string      `json:"last_error,omitempty"`
	LastErrorAt     *time.Time  `json:"last_error_at,omitempty"`
}

const (
	connStatusConnected    = "connected"
	connStatusConnecting   = "connecting"
	connStatusDisconnected = "disconnected"
)

// markConnected 记录实例已连上（长连接收到事件 / webhook 正常受理）。
func (a *Adapter) markConnected() {
	a.connMu.Lock()
	a.connStatus = connStatusConnected
	a.connLastError = ""
	a.connLastErrorAt = time.Time{}
	a.connMu.Unlock()
}

// markDisconnected 记录实例断线 / 启动失败，保留可读错误。
func (a *Adapter) markDisconnected(err error) {
	a.connMu.Lock()
	a.connStatus = connStatusDisconnected
	if err != nil {
		a.connLastError = err.Error()
		a.connLastErrorAt = time.Now()
	}
	a.connMu.Unlock()
}

// markConnecting 记录实例正在建立连接。
func (a *Adapter) markConnecting() {
	a.connMu.Lock()
	a.connStatus = connStatusConnecting
	a.connMu.Unlock()
}

// RecordReconnect 记一次重连（由渠道控制器在实例重建时调用），供「最近重连窗口」统计。
func (a *Adapter) RecordReconnect(t time.Time) {
	if t.IsZero() {
		t = time.Now()
	}
	a.connMu.Lock()
	a.connReconnects = append(a.connReconnects, t)
	// 只保留最近 256 条，避免长期运行无限增长。
	if len(a.connReconnects) > 256 {
		a.connReconnects = append([]time.Time(nil), a.connReconnects[len(a.connReconnects)-256:]...)
	}
	a.connMu.Unlock()
}

// ConnectionStatus 返回实例当前运行态快照（nil-safe 由调用方保证）。
func (a *Adapter) ConnectionStatus() ConnectionStatus {
	_, _, _, _, mode := a.configSnapshot()
	if mode == "" {
		mode = "webhook"
	}
	st := ConnectionStatus{Mode: mode}

	a.connMu.RLock()
	rawStatus := a.connStatus
	st.LastError = a.connLastError
	if !a.connLastErrorAt.IsZero() {
		t := a.connLastErrorAt
		st.LastErrorAt = &t
	}
	if len(a.connReconnects) > 0 {
		st.Reconnects = append([]time.Time(nil), a.connReconnects...)
		last := st.Reconnects[len(st.Reconnects)-1]
		st.LastReconnectAt = &last
	}
	a.connMu.RUnlock()

	if mode == "webhook" {
		// webhook 模式由常驻 HTTP 路由受理，进程在即视为在线。
		st.Status = connStatusConnected
		st.Connected = true
		return st
	}
	if rawStatus == "" {
		rawStatus = connStatusConnecting
	}
	st.Status = rawStatus
	st.Connected = rawStatus == connStatusConnected
	return st
}
