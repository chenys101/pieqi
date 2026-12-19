package installer

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Call records one OSAdapter operation for sequence/no-privilege assertions.
type Call struct {
	Op     string
	Target string
}

// FakeOSAdapter is an in-memory fake covering filesystem, ACL, SID, process,
// service, registry, scheduled task and secret holder operations. It never
// touches the real OS and records every call.
type FakeOSAdapter struct {
	mu            sync.Mutex
	files         map[string][]byte
	dirs          map[string]bool
	aclPlans      map[string]ACLPlan
	aclRecords    map[string]ACLRecord
	sids          map[string]SIDInfo
	nextSID       int
	processes     []ProcessInfo
	services      map[string]ServiceInfo
	registry      map[string]RegistryValue
	tasks         map[string]ScheduledTask
	secretHolders map[string]SecretHolder
	calls         []Call
	failures      map[string]error
	failIf        func(op, target string) error
}

// NewFakeOSAdapter creates an empty fake OS adapter.
func NewFakeOSAdapter() *FakeOSAdapter {
	return &FakeOSAdapter{
		files:         make(map[string][]byte),
		dirs:          make(map[string]bool),
		aclPlans:      make(map[string]ACLPlan),
		aclRecords:    make(map[string]ACLRecord),
		sids:          make(map[string]SIDInfo),
		services:      make(map[string]ServiceInfo),
		registry:      make(map[string]RegistryValue),
		tasks:         make(map[string]ScheduledTask),
		secretHolders: make(map[string]SecretHolder),
		failures:      make(map[string]error),
	}
}

func cleanPath(p string) string {
	return filepath.Clean(p)
}

func (f *FakeOSAdapter) recordLocked(op, target string) error {
	f.calls = append(f.calls, Call{Op: op, Target: target})
	if err, ok := f.failures[op]; ok && err != nil {
		return err
	}
	if f.failIf != nil {
		if err := f.failIf(op, target); err != nil {
			return err
		}
	}
	return nil
}

func (f *FakeOSAdapter) SetFailure(op string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures[op] = err
}

func (f *FakeOSAdapter) SetFailIf(fn func(op, target string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failIf = fn
}

func (f *FakeOSAdapter) ClearFailures() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = make(map[string]error)
	f.failIf = nil
}

func (f *FakeOSAdapter) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

func (f *FakeOSAdapter) CountOp(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Op == op {
			n++
		}
	}
	return n
}

func (f *FakeOSAdapter) HasOp(op string) bool { return f.CountOp(op) > 0 }

func (f *FakeOSAdapter) FileBytes(path string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[cleanPath(path)]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), data...), true
}

func (f *FakeOSAdapter) SeedSID(info SIDInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sids[info.SID] = info
}

func (f *FakeOSAdapter) SeedACL(rec ACLRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec.Path = cleanPath(rec.Path)
	rec.Rights = append([]string(nil), rec.Rights...)
	f.aclRecords[aclKey(rec.Path, rec.Principal, rec.Type)] = rec
}

func (f *FakeOSAdapter) SeedSecretHolder(h SecretHolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h.Path = cleanPath(h.Path)
	f.secretHolders[holderKey(h.Path, h.Holder)] = h
}

func (f *FakeOSAdapter) SeedProcess(p ProcessInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.processes = append(f.processes, p)
}

func aclKey(path, principal, typ string) string {
	return cleanPath(path) + "\x00" + principal + "\x00" + typ
}

func holderKey(path, holder string) string {
	return cleanPath(path) + "\x00" + holder
}

func (f *FakeOSAdapter) Stat(path string) (FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(path)
	if err := f.recordLocked("stat", p); err != nil {
		return FileInfo{}, err
	}
	if data, ok := f.files[p]; ok {
		return FileInfo{Path: p, Exists: true, Size: int64(len(data))}, nil
	}
	if f.dirs[p] {
		return FileInfo{Path: p, Exists: true, IsDir: true}, nil
	}
	return FileInfo{Path: p, Exists: false}, nil
}

func (f *FakeOSAdapter) MkdirAll(path string, mode uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(path)
	if err := f.recordLocked("mkdir_all", p); err != nil {
		return err
	}
	for cur := p; ; cur = filepath.Dir(cur) {
		f.dirs[cur] = true
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
	}
	return nil
}

func (f *FakeOSAdapter) WriteFile(path string, data []byte, mode uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(path)
	if err := f.recordLocked("write_file", p); err != nil {
		return err
	}
	if f.dirs[p] {
		return fmt.Errorf("fake os: %s is a directory", p)
	}
	f.files[p] = append([]byte(nil), data...)
	return nil
}

func (f *FakeOSAdapter) ReadFile(path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(path)
	if err := f.recordLocked("read_file", p); err != nil {
		return nil, err
	}
	data, ok := f.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), data...), nil
}

func (f *FakeOSAdapter) RemoveAll(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(path)
	if err := f.recordLocked("remove_all", p); err != nil {
		return err
	}
	delete(f.files, p)
	delete(f.dirs, p)
	prefix := p + string(filepath.Separator)
	for k := range f.files {
		if strings.HasPrefix(k, prefix) {
			delete(f.files, k)
		}
	}
	for k := range f.dirs {
		if strings.HasPrefix(k, prefix) {
			delete(f.dirs, k)
		}
	}
	for k := range f.aclPlans {
		if k == p || strings.HasPrefix(k, prefix) {
			delete(f.aclPlans, k)
		}
	}
	for k, rec := range f.aclRecords {
		if rec.Path == p || strings.HasPrefix(rec.Path, prefix) {
			delete(f.aclRecords, k)
		}
	}
	return nil
}

func (f *FakeOSAdapter) Rename(oldPath, newPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	oldP := cleanPath(oldPath)
	newP := cleanPath(newPath)
	if err := f.recordLocked("rename", oldP+" -> "+newP); err != nil {
		return err
	}
	data, ok := f.files[oldP]
	if !ok {
		return os.ErrNotExist
	}
	delete(f.files, oldP)
	f.files[newP] = data
	return nil
}

func (f *FakeOSAdapter) ApplyACL(plan ACLPlan) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(plan.Path)
	if err := f.recordLocked("apply_acl", p); err != nil {
		return err
	}
	if p == "" {
		return fmt.Errorf("fake os: empty acl path")
	}
	plan.Path = p
	plan.Entries = append([]ACLEntry(nil), plan.Entries...)
	f.aclPlans[p] = plan
	for k, rec := range f.aclRecords {
		if rec.Path == p {
			delete(f.aclRecords, k)
		}
	}
	for _, e := range plan.Entries {
		rec := ACLRecord{
			Path:      p,
			Principal: e.Principal,
			Type:      e.Type,
			Rights:    append([]string(nil), e.Rights...),
			Inherit:   e.Inherit,
		}
		f.aclRecords[aclKey(p, e.Principal, e.Type)] = rec
	}
	return nil
}

func (f *FakeOSAdapter) ListACLs() ([]ACLRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_acls", ""); err != nil {
		return nil, err
	}
	out := make([]ACLRecord, 0, len(f.aclRecords))
	for _, rec := range f.aclRecords {
		rec.Rights = append([]string(nil), rec.Rights...)
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Principal != out[j].Principal {
			return out[i].Principal < out[j].Principal
		}
		return out[i].Type < out[j].Type
	})
	return out, nil
}

func (f *FakeOSAdapter) RemoveACLPrincipal(path, principal string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := cleanPath(path)
	if err := f.recordLocked("remove_acl_principal", p+"|"+principal); err != nil {
		return err
	}
	for k, rec := range f.aclRecords {
		if cleanPath(rec.Path) == p && rec.Principal == principal {
			delete(f.aclRecords, k)
		}
	}
	if plan, ok := f.aclPlans[p]; ok {
		kept := plan.Entries[:0]
		for _, e := range plan.Entries {
			if e.Principal != principal {
				kept = append(kept, e)
			}
		}
		plan.Entries = kept
		f.aclPlans[p] = plan
	}
	return nil
}

func (f *FakeOSAdapter) EnsureSID(name string) (SIDInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("ensure_sid", name); err != nil {
		return SIDInfo{}, err
	}
	if strings.TrimSpace(name) == "" {
		return SIDInfo{}, fmt.Errorf("fake os: empty sid name")
	}
	for _, info := range f.sids {
		if strings.EqualFold(info.Name, name) {
			return info, nil
		}
	}
	f.nextSID++
	info := SIDInfo{
		SID:       fmt.Sprintf("S-1-5-21-0-0-0-%d", 1000+f.nextSID),
		Name:      name,
		Principal: "installer:" + name,
	}
	f.sids[info.SID] = info
	return info, nil
}

func (f *FakeOSAdapter) ListSIDs() ([]SIDInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_sids", ""); err != nil {
		return nil, err
	}
	out := make([]SIDInfo, 0, len(f.sids))
	for _, info := range f.sids {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SID < out[j].SID })
	return out, nil
}

func (f *FakeOSAdapter) DeleteSID(sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("delete_sid", sid); err != nil {
		return err
	}
	delete(f.sids, sid)
	return nil
}

func (f *FakeOSAdapter) ListProcesses() ([]ProcessInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_processes", ""); err != nil {
		return nil, err
	}
	return append([]ProcessInfo(nil), f.processes...), nil
}

func (f *FakeOSAdapter) ListServices() ([]ServiceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_services", ""); err != nil {
		return nil, err
	}
	out := make([]ServiceInfo, 0, len(f.services))
	for _, s := range f.services {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *FakeOSAdapter) InstallService(spec ServiceInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("install_service", spec.Name); err != nil {
		return err
	}
	f.services[spec.Name] = spec
	return nil
}

func (f *FakeOSAdapter) RemoveService(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("remove_service", name); err != nil {
		return err
	}
	delete(f.services, name)
	return nil
}

func (f *FakeOSAdapter) ListRegistry() ([]RegistryValue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_registry", ""); err != nil {
		return nil, err
	}
	out := make([]RegistryValue, 0, len(f.registry))
	for _, v := range f.registry {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (f *FakeOSAdapter) SetRegistry(value RegistryValue) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("set_registry", value.Path+"\\"+value.Name); err != nil {
		return err
	}
	f.registry[value.Path+"\x00"+value.Name] = value
	return nil
}

func (f *FakeOSAdapter) DeleteRegistry(path, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("delete_registry", path+"\\"+name); err != nil {
		return err
	}
	delete(f.registry, path+"\x00"+name)
	return nil
}

func (f *FakeOSAdapter) ListScheduledTasks() ([]ScheduledTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_scheduled_tasks", ""); err != nil {
		return nil, err
	}
	out := make([]ScheduledTask, 0, len(f.tasks))
	for _, t := range f.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *FakeOSAdapter) CreateScheduledTask(task ScheduledTask) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("create_scheduled_task", task.Name); err != nil {
		return err
	}
	f.tasks[task.Name] = task
	return nil
}

func (f *FakeOSAdapter) DeleteScheduledTask(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("delete_scheduled_task", name); err != nil {
		return err
	}
	delete(f.tasks, name)
	return nil
}

func (f *FakeOSAdapter) AddSecretHolder(holder SecretHolder) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("add_secret_holder", holder.Path+"|"+holder.Holder); err != nil {
		return err
	}
	f.secretHolders[holderKey(holder.Path, holder.Holder)] = holder
	return nil
}

func (f *FakeOSAdapter) ListSecretHolders() ([]SecretHolder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("list_secret_holders", ""); err != nil {
		return nil, err
	}
	out := make([]SecretHolder, 0, len(f.secretHolders))
	for _, h := range f.secretHolders {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Holder < out[j].Holder
	})
	return out, nil
}

func (f *FakeOSAdapter) RemoveSecretHolder(holder SecretHolder) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.recordLocked("remove_secret_holder", holder.Path+"|"+holder.Holder); err != nil {
		return err
	}
	delete(f.secretHolders, holderKey(holder.Path, holder.Holder))
	return nil
}
