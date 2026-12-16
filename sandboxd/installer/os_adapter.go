package installer

// FileInfo is a minimal read-only stat result from the OS adapter.
type FileInfo struct {
	Path   string
	Exists bool
	IsDir  bool
	Size   int64
}

// ACLEntry is one allow/deny ACE in an ACL plan.
type ACLEntry struct {
	Principal string   `json:"principal"`
	Type      string   `json:"type"`
	Rights    []string `json:"rights"`
	Inherit   bool     `json:"inherit,omitempty"`
}

// ACLPlan describes the ACL to apply to one path.
type ACLPlan struct {
	Path    string     `json:"path"`
	Entries []ACLEntry `json:"entries"`
}

// ACLRecord is one materialized ACE reported by ListACLs.
type ACLRecord struct {
	Path      string   `json:"path"`
	Principal string   `json:"principal"`
	Type      string   `json:"type"`
	Rights    []string `json:"rights"`
	Inherit   bool     `json:"inherit,omitempty"`
}

// SIDInfo describes a sandbox/attempt SID known to the OS adapter.
type SIDInfo struct {
	SID       string `json:"sid"`
	Name      string `json:"name"`
	Principal string `json:"principal,omitempty"`
}

// ProcessInfo is a read-only process listing entry.
type ProcessInfo struct {
	PID  int    `json:"pid"`
	Name string `json:"name,omitempty"`
	User string `json:"user,omitempty"`
}

// ServiceInfo is a Windows service entry. The installer design forbids a
// LocalSystem service daemon; service operations exist on the adapter so tests
// can prove they are never called.
type ServiceInfo struct {
	Name       string `json:"name"`
	BinaryPath string `json:"binary_path,omitempty"`
	Account    string `json:"account,omitempty"`
}

// RegistryValue is a registry value entry (fake/plan only).
type RegistryValue struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ScheduledTask is a per-user ONLOGON scheduled task (fake/plan only).
type ScheduledTask struct {
	Name    string `json:"name"`
	User    string `json:"user"`
	Command string `json:"command"`
	Delayed bool   `json:"delayed,omitempty"`
	Limited bool   `json:"limited,omitempty"`
}

// SecretHolder is a deny-read/secret holder record used by the reaper.
type SecretHolder struct {
	Path   string `json:"path"`
	Holder string `json:"holder"`
}

// OSAdapter abstracts every privileged OS operation (filesystem, ACL, SID,
// process, service, registry, scheduled task, secret holders). Production
// implementations require M5-0A signing and a real elevated installer and are
// not implemented in this ticket; tests use FakeOSAdapter or DisabledOSAdapter.
type OSAdapter interface {
	Stat(path string) (FileInfo, error)
	MkdirAll(path string, mode uint32) error
	WriteFile(path string, data []byte, mode uint32) error
	ReadFile(path string) ([]byte, error)
	RemoveAll(path string) error
	Rename(oldPath, newPath string) error

	ApplyACL(plan ACLPlan) error
	ListACLs() ([]ACLRecord, error)
	RemoveACLPrincipal(path, principal string) error

	EnsureSID(name string) (SIDInfo, error)
	ListSIDs() ([]SIDInfo, error)
	DeleteSID(sid string) error

	ListProcesses() ([]ProcessInfo, error)
	ListServices() ([]ServiceInfo, error)
	InstallService(spec ServiceInfo) error
	RemoveService(name string) error

	ListRegistry() ([]RegistryValue, error)
	SetRegistry(value RegistryValue) error
	DeleteRegistry(path, name string) error

	ListScheduledTasks() ([]ScheduledTask, error)
	CreateScheduledTask(task ScheduledTask) error
	DeleteScheduledTask(name string) error

	AddSecretHolder(holder SecretHolder) error
	ListSecretHolders() ([]SecretHolder, error)
	RemoveSecretHolder(holder SecretHolder) error
}

// DisabledOSAdapter is the fail-closed production placeholder: every method
// returns ErrSystemMutationDisabled. It never calls sc/reg/schtasks/icacls or
// any real OS API.
type DisabledOSAdapter struct{}

func (DisabledOSAdapter) Stat(string) (FileInfo, error) {
	return FileInfo{}, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) MkdirAll(string, uint32) error { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) WriteFile(string, []byte, uint32) error {
	return ErrSystemMutationDisabled
}
func (DisabledOSAdapter) ReadFile(string) ([]byte, error) { return nil, ErrSystemMutationDisabled }
func (DisabledOSAdapter) RemoveAll(string) error          { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) Rename(string, string) error     { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) ApplyACL(ACLPlan) error          { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) ListACLs() ([]ACLRecord, error)  { return nil, ErrSystemMutationDisabled }
func (DisabledOSAdapter) RemoveACLPrincipal(string, string) error {
	return ErrSystemMutationDisabled
}
func (DisabledOSAdapter) EnsureSID(string) (SIDInfo, error) {
	return SIDInfo{}, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) ListSIDs() ([]SIDInfo, error) { return nil, ErrSystemMutationDisabled }
func (DisabledOSAdapter) DeleteSID(string) error       { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) ListProcesses() ([]ProcessInfo, error) {
	return nil, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) ListServices() ([]ServiceInfo, error) {
	return nil, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) InstallService(ServiceInfo) error { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) RemoveService(string) error       { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) ListRegistry() ([]RegistryValue, error) {
	return nil, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) SetRegistry(RegistryValue) error { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) DeleteRegistry(string, string) error {
	return ErrSystemMutationDisabled
}
func (DisabledOSAdapter) ListScheduledTasks() ([]ScheduledTask, error) {
	return nil, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) CreateScheduledTask(ScheduledTask) error {
	return ErrSystemMutationDisabled
}
func (DisabledOSAdapter) DeleteScheduledTask(string) error { return ErrSystemMutationDisabled }
func (DisabledOSAdapter) AddSecretHolder(SecretHolder) error {
	return ErrSystemMutationDisabled
}
func (DisabledOSAdapter) ListSecretHolders() ([]SecretHolder, error) {
	return nil, ErrSystemMutationDisabled
}
func (DisabledOSAdapter) RemoveSecretHolder(SecretHolder) error {
	return ErrSystemMutationDisabled
}
