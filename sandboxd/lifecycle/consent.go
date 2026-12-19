package lifecycle

import (
	"fmt"
	"strings"
	"time"
)

// ConsentVersion 是当前显式同意文本/范围版本；版本变化要求用户重新显式同意。
const ConsentVersion = 1

// ConsentRecord 记录用户的显式同意：版本、用户、时间。
type ConsentRecord struct {
	Version   int       `json:"version"`
	User      string    `json:"user"`
	GrantedAt time.Time `json:"granted_at"`
}

// Validate 校验同意记录：版本匹配、用户为当前用户且非系统账户、时间合法。
func (c ConsentRecord) Validate(currentUser string, now time.Time) error {
	if c.Version != ConsentVersion {
		return fmt.Errorf("%w: version %d != %d", ErrConsentInvalid, c.Version, ConsentVersion)
	}
	if IsReservedSystemAccount(c.User) {
		return fmt.Errorf("%w: reserved account %q", ErrConsentInvalid, c.User)
	}
	if strings.TrimSpace(currentUser) == "" || !strings.EqualFold(strings.TrimSpace(c.User), strings.TrimSpace(currentUser)) {
		return fmt.Errorf("%w: user %q is not current user %q", ErrConsentInvalid, c.User, currentUser)
	}
	if c.GrantedAt.IsZero() {
		return fmt.Errorf("%w: missing granted_at", ErrConsentInvalid)
	}
	if !now.IsZero() && c.GrantedAt.After(now.Add(5*time.Minute)) {
		return fmt.Errorf("%w: granted_at %s is in the future", ErrConsentInvalid, c.GrantedAt.Format(time.RFC3339))
	}
	return nil
}
