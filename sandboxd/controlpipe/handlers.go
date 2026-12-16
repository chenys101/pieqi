package controlpipe

import (
	"fmt"
	"strings"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func (sess *session) dispatch(msg contract.Message) error {
	switch msg.Kind {
	case contract.KindLeasePlanApply:
		return sess.handleLeasePlanApply(msg)
	case contract.KindValidateWrite:
		return sess.handleValidateWrite(msg)
	case contract.KindInfo:
		return sess.handleInfo(msg)
	case contract.KindResolve:
		var req contract.ResolveRequest
		if err := msg.DecodePayloadStrict(&req); err != nil {
			res := contract.ResolveResult{
				RequestID: msg.RequestID, OK: false,
				Error: wireErrorOf(err, contract.CodeProtocolError),
			}
			return sess.sendPayload(contract.KindResolveResult, msg.RequestID, res)
		}
		res := contract.ResolveResult{
			RequestID: msg.RequestID, OK: false, RequestedPath: req.RequestedPath,
			Error: contract.NewError(contract.CodeUnsupportedOperation, "resolve is not implemented in M5-2b control-plane prototype"),
		}
		return sess.sendPayload(contract.KindResolveResult, msg.RequestID, res)
	case contract.KindSelfTest:
		res := contract.SelfTestResponse{
			RequestID: msg.RequestID, OK: false, ContractVersion: contract.ContractVersion,
			Error: contract.NewError(contract.CodeUnsupportedOperation, "selftest is not implemented in M5-2b control-plane prototype"),
		}
		return sess.sendPayload(contract.KindSelfTestResult, msg.RequestID, res)
	case contract.KindExec, contract.KindExecFrame:
		return sess.sendTopLevelError(contract.KindExecFrame, msg.RequestID,
			contract.NewError(contract.CodeExecNotAllowed, "exec is not available on the M5-2b control-plane prototype"))
	case contract.KindHello:
		return sess.sendTopLevelError(contract.KindHelloResult, msg.RequestID,
			contract.NewError(contract.CodeInvalidRequest, "session already handshaked"))
	default:
		if rk, ok := resultKindFor(msg.Kind); ok {
			res := OperationResult{
				RequestID: msg.RequestID, OK: false,
				Error: contract.NewError(contract.CodeUnsupportedOperation,
					fmt.Sprintf("message kind %q is not supported by M5-2b control-plane prototype", msg.Kind)),
			}
			return sess.sendPayload(rk, msg.RequestID, res)
		}
		return sess.sendTopLevelError(contract.KindHelloResult, msg.RequestID,
			contract.NewError(contract.CodeUnsupportedOperation, fmt.Sprintf("message kind %q is not supported", msg.Kind)))
	}
}

func (sess *session) handleLeasePlanApply(msg contract.Message) error {
	var req contract.ApplyLeasePlanRequest
	if err := msg.DecodePayloadStrict(&req); err != nil {
		resp := contract.ApplyLeasePlanResponse{
			RequestID: msg.RequestID, OK: false,
			Error: wireErrorOf(err, contract.CodeProtocolError),
		}
		return sess.sendPayload(contract.KindLeasePlanApplyRes, msg.RequestID, resp)
	}
	if strings.TrimSpace(req.RequestID) == "" {
		req.RequestID = msg.RequestID
	} else if req.RequestID != msg.RequestID {
		resp := contract.ApplyLeasePlanResponse{
			RequestID: msg.RequestID, OK: false,
			Error: contract.NewError(contract.CodeInvalidRequest, "lease_plan_apply payload request_id does not match envelope request_id"),
		}
		return sess.sendPayload(contract.KindLeasePlanApplyRes, msg.RequestID, resp)
	}
	srv := sess.srv
	srv.leaseMu.Lock()
	next, werr := contract.ApplyLeasePlanState(srv.leaseState, req)
	if werr == nil {
		srv.leaseState = next
	}
	srv.leaseMu.Unlock()
	resp := contract.ApplyLeasePlanResponse{RequestID: msg.RequestID, OK: werr == nil}
	if werr != nil {
		resp.Error = werr
	} else {
		resp.AppliedRevision = next.Revision
		if digest, err := contract.PlanDigest(req.Plan); err == nil {
			resp.PlanDigest = digest
		}
	}
	return sess.sendPayload(contract.KindLeasePlanApplyRes, msg.RequestID, resp)
}

func (sess *session) handleValidateWrite(msg contract.Message) error {
	var req contract.ValidateWriteRequest
	if err := msg.DecodePayloadStrict(&req); err != nil {
		res := contract.ValidateWriteResult{
			RequestID: msg.RequestID, OK: false,
			Rejection: wireErrorOf(err, contract.CodeProtocolError),
		}
		return sess.sendPayload(contract.KindValidateWriteRes, msg.RequestID, res)
	}
	if strings.TrimSpace(req.RequestID) == "" {
		req.RequestID = msg.RequestID
	} else if req.RequestID != msg.RequestID {
		res := contract.ValidateWriteResult{
			RequestID: msg.RequestID, OK: false,
			Rejection: contract.NewError(contract.CodeInvalidRequest, "validate_write payload request_id does not match envelope request_id"),
		}
		return sess.sendPayload(contract.KindValidateWriteRes, msg.RequestID, res)
	}
	sess.srv.leaseMu.Lock()
	rev := sess.srv.leaseState.Revision
	sess.srv.leaseMu.Unlock()
	view := contract.ServerView{
		AppliedRevision: rev,
		ForbiddenPaths:  append([]string(nil), sess.srv.cfg.ForbiddenPaths...),
	}
	res := contract.EvaluateValidateWrite(req, view)
	res.RequestID = msg.RequestID
	return sess.sendPayload(contract.KindValidateWriteRes, msg.RequestID, res)
}

func (sess *session) handleInfo(msg contract.Message) error {
	var req InfoRequest
	if len(msg.Payload) > 0 {
		if err := msg.DecodePayloadStrict(&req); err != nil {
			res := InfoResult{
				RequestID: msg.RequestID, OK: false, ContractVersion: contract.ContractVersion,
				Error: wireErrorOf(err, contract.CodeProtocolError),
			}
			return sess.sendPayload(contract.KindInfoResult, msg.RequestID, res)
		}
	}
	if req.RequestID != "" && req.RequestID != msg.RequestID {
		res := InfoResult{
			RequestID: msg.RequestID, OK: false, ContractVersion: contract.ContractVersion,
			Error: contract.NewError(contract.CodeInvalidRequest, "info payload request_id does not match envelope request_id"),
		}
		return sess.sendPayload(contract.KindInfoResult, msg.RequestID, res)
	}
	res := InfoResult{
		RequestID:       msg.RequestID,
		OK:              true,
		ContractVersion: contract.ContractVersion,
		Backend:         sess.srv.cfg.ServerProfile.Backend,
		Profile:         sess.srv.cfg.ServerProfile,
	}
	return sess.sendPayload(contract.KindInfoResult, msg.RequestID, res)
}
