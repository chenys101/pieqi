package contract

import (
	"fmt"
	"strings"
)

// SelfTest 状态/探针类型。
const (
	SelfTestPass    = "pass"
	SelfTestFail    = "fail"
	SelfTestSkipped = "skipped"

	SelfTestKindPositive = "positive"
	SelfTestKindNegative = "negative"
	SelfTestKindACLDeny  = "acl_denial"
)

// SelfTestRequest 主动健康/SelfTest 请求（能力声明必须由实测探针背书，不能读状态文件自证）。
type SelfTestRequest struct {
	RequestID       string        `json:"request_id"`
	TimeoutMS       int           `json:"timeout_ms"`
	Capabilities    []FeatureFlag `json:"capabilities,omitempty"`
	IncludeOptional bool          `json:"include_optional,omitempty"`
}

// SelfTestItem 单项探针结果。
type SelfTestItem struct {
	Name         string       `json:"name"`
	Kind         string       `json:"kind"`
	Capability   FeatureFlag  `json:"capability,omitempty"`
	Required     bool         `json:"required"`
	Status       string       `json:"status"`
	Evidence     string       `json:"evidence,omitempty"`
	ReasonCode   string       `json:"reason_code,omitempty"`
	DenialSource DenialSource `json:"denial_source,omitempty"`
	CheckedAt    string       `json:"checked_at,omitempty"`
}

// SelfTestResponse 探针结果 + 经实测背书的能力集合。
type SelfTestResponse struct {
	RequestID       string         `json:"request_id"`
	OK              bool           `json:"ok"`
	ContractVersion int            `json:"contract_version"`
	Backend         string         `json:"backend,omitempty"`
	Items           []SelfTestItem `json:"items,omitempty"`
	Capabilities    []FeatureFlag  `json:"capabilities,omitempty"`
	Error           *WireError     `json:"error,omitempty"`
}

// ValidateSelfTestRequest 校验 SelfTest 请求（未知能力拒绝）。
func ValidateSelfTestRequest(req SelfTestRequest) *WireError {
	if strings.TrimSpace(req.RequestID) == "" {
		return NewError(CodeInvalidRequest, "selftest request_id is required")
	}
	if req.TimeoutMS < 0 {
		return NewError(CodeInvalidRequest, "selftest timeout_ms must be >= 0")
	}
	for _, cap := range req.Capabilities {
		if !IsKnownFeatureFlag(cap) {
			return NewError(CodeUnsupportedFeature, fmt.Sprintf("unknown selftest capability %q", cap))
		}
	}
	return nil
}

// ValidateSelfTestResponse 校验响应与能力背书：
//   - 每条 item 的 kind/status 合法；ACL 拒绝探针只能是 tool_best_effort（不得权威 OS 来源）；
//   - OK=true 时所有 Required 探针必须 pass，否则 selftest_failed；
//   - Capabilities 中的每个能力必须有 pass 且有 Evidence 的对应探针，否则 capability_unverified。
func ValidateSelfTestResponse(resp SelfTestResponse) *WireError {
	if resp.Error != nil && !resp.OK {
		return nil
	}
	if resp.ContractVersion != ContractVersion {
		return &WireError{
			Code:    CodeVersionIncompatible,
			Message: fmt.Sprintf("selftest contract_version %d != %d", resp.ContractVersion, ContractVersion),
		}
	}
	if !resp.OK {
		return NewError(CodeInvalidRequest, "selftest ok=false without error")
	}
	backed := make(map[FeatureFlag]bool)
	for i, item := range resp.Items {
		if strings.TrimSpace(item.Name) == "" {
			return NewError(CodeInvalidRequest, fmt.Sprintf("selftest item[%d].name is required", i))
		}
		switch item.Status {
		case SelfTestPass, SelfTestFail, SelfTestSkipped:
		default:
			return NewError(CodeInvalidRequest, fmt.Sprintf("selftest item %q has invalid status %q", item.Name, item.Status))
		}
		switch item.Kind {
		case SelfTestKindPositive, SelfTestKindNegative, SelfTestKindACLDeny:
		default:
			return NewError(CodeInvalidRequest, fmt.Sprintf("selftest item %q has invalid kind %q", item.Name, item.Kind))
		}
		if item.Capability != "" && !IsKnownFeatureFlag(item.Capability) {
			return NewError(CodeUnsupportedFeature, fmt.Sprintf("selftest item %q declares unknown capability %q", item.Name, item.Capability))
		}
		if item.Kind == SelfTestKindACLDeny {
			if item.DenialSource != "" {
				if werr := ValidateDenialSource(item.DenialSource); werr != nil {
					return werr
				}
				if item.DenialSource.IsAuthoritativeOS() {
					return NewError(CodeInvalidDenialSource,
						fmt.Sprintf("selftest ACL denial item %q must use tool_best_effort, not %q", item.Name, item.DenialSource))
				}
			}
		} else if item.DenialSource != "" {
			if werr := ValidateDenialSource(item.DenialSource); werr != nil {
				return werr
			}
		}
		if item.Required && item.Status != SelfTestPass {
			return NewError(CodeSelfTestFailed, fmt.Sprintf("required selftest item %q status=%s", item.Name, item.Status))
		}
		if item.Status == SelfTestPass && strings.TrimSpace(item.Evidence) != "" && item.Capability != "" {
			backed[item.Capability] = true
		}
	}
	for _, cap := range resp.Capabilities {
		if !IsKnownFeatureFlag(cap) {
			return NewError(CodeUnsupportedFeature, fmt.Sprintf("selftest declares unknown capability %q", cap))
		}
		if !backed[cap] {
			return NewError(CodeCapabilityUnverified,
				fmt.Sprintf("capability %q has no passing selftest probe with evidence", cap))
		}
	}
	return nil
}
