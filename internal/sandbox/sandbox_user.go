package sandbox

import (
	"encoding/json"
	"errors"
	"strings"
)

// parseSandboxSIDFromStatusJSON 解析 `srt-win status` 的 JSON 输出，取出沙箱主体账户
// 的 SID（user.user.sid）。独立函数便于跨平台单测。
func parseSandboxSIDFromStatusJSON(out []byte) (string, error) {
	var st struct {
		User struct {
			User struct {
				Exists bool   `json:"exists"`
				SID    string `json:"sid"`
			} `json:"user"`
		} `json:"user"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return "", errors.New("sandbox sid discovery: srt-win status output is not valid JSON")
	}
	if !st.User.User.Exists {
		return "", errors.New("sandbox sid discovery: srt-win sandbox user is not provisioned")
	}
	sid := strings.TrimSpace(st.User.User.SID)
	if err := ValidateSandboxSID(sid); err != nil {
		return "", errors.New("sandbox sid discovery: srt-win sandbox user SID is invalid")
	}
	return sid, nil
}
