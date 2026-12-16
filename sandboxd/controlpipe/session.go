package controlpipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

type session struct {
	srv           *Server
	stream        Stream
	handshakeDone bool
	negotiated    contract.HelloResponse
	seen          map[string]struct{}
	order         []string
}

func (s *Server) serveSession(conn platformConn) {
	sess := &session{
		srv:    s,
		stream: conn.stream,
		seen:   make(map[string]struct{}),
	}
	sess.run()
}

func (sess *session) rememberRequestID(id string) bool {
	if _, dup := sess.seen[id]; dup {
		return false
	}
	if len(sess.order) >= sess.srv.cfg.MaxRequestIDs {
		oldest := sess.order[0]
		sess.order = sess.order[1:]
		delete(sess.seen, oldest)
	}
	sess.seen[id] = struct{}{}
	sess.order = append(sess.order, id)
	return true
}

func (sess *session) run() {
	_ = sess.stream.SetReadDeadline(time.Now().Add(sess.srv.cfg.HandshakeTimeout))
	payload, err := readFrameLimited(sess.stream, sess.srv.cfg.MaxFrameBytes)
	if err != nil {
		sess.handleReadError(err)
		return
	}
	msg, err := contract.UnmarshalMessage(payload)
	if err != nil {
		env := parseRawEnvelope(payload)
		werr := wireErrorOf(err, contract.CodeProtocolError)
		_ = writeBestEffortError(sess.stream, sess.srv.cfg.WriteTimeout,
			resultKindOr(env.Kind, contract.KindHelloResult), env.RequestID, werr)
		return
	}
	if msg.Kind != contract.KindHello {
		_ = writeBestEffortError(sess.stream, sess.srv.cfg.WriteTimeout,
			resultKindOr(string(msg.Kind), contract.KindHelloResult), msg.RequestID,
			contract.NewError(CodeHandshakeRequired, "first message must be hello handshake"))
		return
	}
	var hello contract.HelloRequest
	if err := msg.DecodePayloadStrict(&hello); err != nil {
		resp := contract.HelloResponse{
			RequestID: msg.RequestID, OK: false,
			Error: wireErrorOf(err, contract.CodeProtocolError),
		}
		_ = sess.sendPayload(contract.KindHelloResult, msg.RequestID, resp)
		return
	}
	if strings.TrimSpace(hello.RequestID) == "" {
		hello.RequestID = msg.RequestID
	} else if hello.RequestID != msg.RequestID {
		resp := contract.HelloResponse{
			RequestID: msg.RequestID, OK: false,
			Error: contract.NewError(contract.CodeInvalidRequest, "hello payload request_id does not match envelope request_id"),
		}
		_ = sess.sendPayload(contract.KindHelloResult, msg.RequestID, resp)
		return
	}
	resp := contract.NegotiateHello(hello, sess.srv.cfg.ServerProfile)
	if err := sess.sendPayload(contract.KindHelloResult, msg.RequestID, resp); err != nil {
		return
	}
	if !resp.OK {
		return
	}
	sess.handshakeDone = true
	sess.negotiated = resp
	sess.rememberRequestID(msg.RequestID)

	for {
		_ = sess.stream.SetReadDeadline(time.Now().Add(sess.srv.cfg.ReadTimeout))
		payload, err := readFrameLimited(sess.stream, sess.srv.cfg.MaxFrameBytes)
		if err != nil {
			sess.handleReadError(err)
			return
		}
		msg, err := contract.UnmarshalMessage(payload)
		if err != nil {
			env := parseRawEnvelope(payload)
			werr := wireErrorOf(err, contract.CodeProtocolError)
			_ = writeBestEffortError(sess.stream, sess.srv.cfg.WriteTimeout,
				resultKindOr(env.Kind, contract.KindHelloResult), env.RequestID, werr)
			return
		}
		if !sess.rememberRequestID(msg.RequestID) {
			_ = writeBestEffortError(sess.stream, sess.srv.cfg.WriteTimeout,
				resultKindOr(string(msg.Kind), contract.KindHelloResult), msg.RequestID,
				contract.NewError(CodeDuplicateRequest, "duplicate request_id in session"))
			continue
		}
		if err := sess.dispatch(msg); err != nil {
			return
		}
	}
}

func (sess *session) handleReadError(err error) {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		_ = writeBestEffortError(sess.stream, sess.srv.cfg.WriteTimeout,
			contract.KindHelloResult, "timeout", contract.NewError(CodeTimeout, "control pipe read timeout"))
		return
	}
	var werr *contract.WireError
	if errors.As(err, &werr) {
		_ = writeBestEffortError(sess.stream, sess.srv.cfg.WriteTimeout,
			contract.KindHelloResult, "protocol-error", werr)
	}
}

func (sess *session) sendPayload(kind contract.MessageKind, requestID string, payload any) error {
	msg, err := contract.NewMessage(kind, requestID, payload)
	if err != nil {
		return err
	}
	_ = sess.stream.SetWriteDeadline(time.Now().Add(sess.srv.cfg.WriteTimeout))
	return contract.WriteMessage(sess.stream, msg)
}

func (sess *session) sendTopLevelError(kind contract.MessageKind, requestID string, werr *contract.WireError) error {
	msg, err := contract.NewMessage(kind, requestID, nil)
	if err != nil {
		return err
	}
	msg.Error = werr
	_ = sess.stream.SetWriteDeadline(time.Now().Add(sess.srv.cfg.WriteTimeout))
	return contract.WriteMessage(sess.stream, msg)
}

func readFrameLimited(r io.Reader, max int) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3])
	if n == 0 {
		return nil, contract.NewError(contract.CodeProtocolError, "empty frame")
	}
	if int(n) > max {
		return nil, &contract.WireError{
			Code:    contract.CodeFrameTooLarge,
			Message: fmt.Sprintf("frame too large: %d > %d", n, max),
		}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, err
		}
		return nil, contract.NewError(contract.CodeProtocolError, "truncated frame")
	}
	return buf, nil
}

func wireErrorOf(err error, fallbackCode string) *contract.WireError {
	var we *contract.WireError
	if errors.As(err, &we) && we != nil {
		return we
	}
	return contract.NewError(fallbackCode, err.Error())
}

type rawEnvelope struct {
	ContractVersion int    `json:"contract_version"`
	RequestID       string `json:"request_id"`
	Kind            string `json:"kind"`
}

func parseRawEnvelope(payload []byte) rawEnvelope {
	var env rawEnvelope
	_ = json.Unmarshal(payload, &env)
	if strings.TrimSpace(env.RequestID) == "" {
		env.RequestID = "protocol-error"
	}
	return env
}

func resultKindFor(kind contract.MessageKind) (contract.MessageKind, bool) {
	switch strings.ToLower(strings.TrimSpace(string(kind))) {
	case string(contract.KindHello):
		return contract.KindHelloResult, true
	case string(contract.KindLeasePlanApply):
		return contract.KindLeasePlanApplyRes, true
	case string(contract.KindResolve):
		return contract.KindResolveResult, true
	case string(contract.KindValidateWrite):
		return contract.KindValidateWriteRes, true
	case string(contract.KindKill):
		return contract.KindKillResult, true
	case string(contract.KindDestroy):
		return contract.KindDestroyResult, true
	case string(contract.KindEvents):
		return contract.KindEventsResult, true
	case string(contract.KindEventsAck):
		return contract.KindEventsAckResult, true
	case string(contract.KindSelfTest):
		return contract.KindSelfTestResult, true
	case string(contract.KindInfo):
		return contract.KindInfoResult, true
	case string(contract.KindExec):
		return contract.KindExecFrame, true
	default:
		return "", false
	}
}

func resultKindOr(kind string, fallback contract.MessageKind) contract.MessageKind {
	if rk, ok := resultKindFor(contract.MessageKind(kind)); ok {
		return rk
	}
	return fallback
}

func writeBestEffortError(w Stream, timeout time.Duration, kind contract.MessageKind, requestID string, werr *contract.WireError) error {
	if strings.TrimSpace(requestID) == "" {
		requestID = "protocol-error"
	}
	msg, err := contract.NewMessage(kind, requestID, nil)
	if err != nil {
		return err
	}
	msg.Error = werr
	_ = w.SetWriteDeadline(time.Now().Add(timeout))
	return contract.WriteMessage(w, msg)
}
