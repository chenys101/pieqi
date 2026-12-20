// Package lifecycle 实现 sandboxd 每用户后台进程的生命周期模型（M5-2a）：
// 状态机、显式同意门、登录自启抽象、单实例互斥锁、原子状态存储、版本兼容检查，
// 以及升级/回滚/卸载/repair 语义。
//
// 本包不执行任何真实系统修改：注册表 Run 键、启动文件夹、计划任务、服务控制、
// 真实进程启停都只通过接口注入 fake/内存/临时文件实现；Windows 专用入口只返回
// 禁用错误或生成不可执行的计划描述。真实安装/卸载/自启注册留 M5-3（提权 installer）
// 与 M5-6（真机演练）。sandbox.enabled 默认仍为 false。
package lifecycle

import "fmt"

// State 是每用户后台进程的持久化生命周期状态。
type State string

const (
	StateNotInstalled    State = "not_installed"
	StateConsentRequired State = "consent_required"
	StateInstalled       State = "installed"
	StateStopped         State = "stopped"
	StateRunning         State = "running"
	StateDraining        State = "draining"
)

// AllStates 返回全部合法状态（用于表驱动测试与校验）。
func AllStates() []State {
	return []State{
		StateNotInstalled,
		StateConsentRequired,
		StateInstalled,
		StateStopped,
		StateRunning,
		StateDraining,
	}
}

// Valid 报告状态是否属于冻结集合。
func (s State) Valid() bool {
	switch s {
	case StateNotInstalled, StateConsentRequired, StateInstalled, StateStopped, StateRunning, StateDraining:
		return true
	default:
		return false
	}
}

// Event 是驱动状态迁移的事件/动作。
type Event string

const (
	EventInstall          Event = "install"
	EventGrantConsent     Event = "grant_consent"
	EventDeclineConsent   Event = "decline_consent"
	EventRevokeConsent    Event = "revoke_consent"
	EventEnableAutostart  Event = "enable_autostart"
	EventDisableAutostart Event = "disable_autostart"
	EventStart            Event = "start"
	EventBeginDrain       Event = "begin_drain"
	EventDrainComplete    Event = "drain_complete"
	EventDrainTimeout     Event = "drain_timeout"
	EventStop             Event = "stop"
	EventProcessExit      Event = "process_exit"
	EventUpgradeStart     Event = "upgrade_start"
	EventUpgradeComplete  Event = "upgrade_complete"
	EventRollback         Event = "rollback"
	EventUninstall        Event = "uninstall"
	EventRepair           Event = "repair"
)

// AllEvents 返回全部事件（用于合法/非法迁移表驱动测试）。
func AllEvents() []Event {
	return []Event{
		EventInstall,
		EventGrantConsent,
		EventDeclineConsent,
		EventRevokeConsent,
		EventEnableAutostart,
		EventDisableAutostart,
		EventStart,
		EventBeginDrain,
		EventDrainComplete,
		EventDrainTimeout,
		EventStop,
		EventProcessExit,
		EventUpgradeStart,
		EventUpgradeComplete,
		EventRollback,
		EventUninstall,
		EventRepair,
	}
}

// transitions 是唯一合法迁移表。
//
// 语义要点：
//   - consent_required：payload 已安装但无有效同意；不注册自启、不启动进程。
//   - installed：已记录有效同意、未运行（自启可已注册）。
//   - stopped：有效同意仍在、进程已干净停止。
//   - running/draining：运行与排空；drain 超时回 running（abort/回滚旧版本继续运行）。
//   - revoke/decline 同意后回到 consent_required（后台已停止、自启已注销），
//     必须重新显式同意才能再次启动。
var transitions = map[State]map[Event]State{
	StateNotInstalled: {
		EventInstall:   StateConsentRequired,
		EventUninstall: StateNotInstalled, // 幂等卸载
	},
	StateConsentRequired: {
		EventGrantConsent:   StateInstalled,
		EventDeclineConsent: StateConsentRequired, // 拒绝同意：保持无同意状态
		EventRevokeConsent:  StateConsentRequired, // 幂等撤回
		EventRepair:         StateConsentRequired,
		EventUninstall:      StateNotInstalled,
	},
	StateInstalled: {
		EventStart:            StateRunning,
		EventStop:             StateStopped,
		EventRevokeConsent:    StateConsentRequired,
		EventEnableAutostart:  StateInstalled,
		EventDisableAutostart: StateInstalled,
		EventUpgradeComplete:  StateInstalled,
		EventRollback:         StateInstalled,
		EventRepair:           StateInstalled,
		EventUninstall:        StateNotInstalled,
	},
	StateStopped: {
		EventStart:            StateRunning,
		EventStop:             StateStopped,
		EventRevokeConsent:    StateConsentRequired,
		EventEnableAutostart:  StateStopped,
		EventDisableAutostart: StateStopped,
		EventUpgradeComplete:  StateInstalled,
		EventRollback:         StateInstalled,
		EventRepair:           StateInstalled,
		EventUninstall:        StateNotInstalled,
	},
	StateRunning: {
		EventBeginDrain:   StateDraining,
		EventStop:         StateStopped,
		EventProcessExit:  StateStopped,
		EventUpgradeStart: StateDraining,
		EventUninstall:    StateDraining,
	},
	StateDraining: {
		EventDrainComplete: StateStopped,
		EventDrainTimeout:  StateRunning,
		EventStop:          StateStopped,
	},
}

// Transition 返回 (state, event) 的下一状态；非法迁移返回包装 ErrIllegalTransition 的错误。
func Transition(state State, event Event) (State, error) {
	if !state.Valid() {
		return "", fmt.Errorf("%w: unknown state %q + %s", ErrIllegalTransition, state, event)
	}
	next, ok := transitions[state][event]
	if !ok {
		return "", fmt.Errorf("%w: %s + %s", ErrIllegalTransition, state, event)
	}
	return next, nil
}

// IsLegalTransition 报告迁移是否合法（供测试与文档表使用）。
func IsLegalTransition(state State, event Event) bool {
	_, err := Transition(state, event)
	return err == nil
}
