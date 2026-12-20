package sandbox

// TokenFacts is the native Windows token/process identity snapshot used by the
// sandbox doctor probe (2.6): TokenUser=SID, restricted token, Medium integrity,
// Elevation=0 and Job membership, plus optional write-root capability result.
type TokenFacts struct {
	UserSID        string   `json:"user_sid"`
	Restricted     bool     `json:"restricted"`
	RestrictedSIDs []string `json:"restricted_sids,omitempty"`
	IntegrityRID   uint32   `json:"integrity_rid"`
	Elevated       bool     `json:"elevated"`
	ElevationType  uint32   `json:"elevation_type"`
	InJob          bool     `json:"in_job"`
}
