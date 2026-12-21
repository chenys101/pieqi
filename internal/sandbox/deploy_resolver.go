package sandbox

import "github.com/chenys101/pieqi/sandboxd/trust"

// 统一机器级 srt-win 部署解析器（契约 v5 P1）：
//   - 优先级：显式运维 override（PIEQI_SANDBOX_SRTWIN_OVERRIDE=1 +
//     PIEQI_SANDBOX_SRTWIN_PATH，仍须完整路径/信任/ACL 校验）→ 注册表
//     HKLM\SOFTWARE\pieqi\srt（64 位视图）→ legacy 迁移回退（env/默认
//     C:\ProgramData\pqsrt\srt-win.exe，带 deprecation 告警）→ fail-closed。
//   - 未显式开启 override 时，PIEQI_SANDBOX_SRTWIN_PATH 不得覆盖注册表权威
//     （忽略并告警）；注册表键存在但不完整/非法时 fail-closed，不回退 legacy。
//   - 注册表契约：Schema(DWORD==1)、InstallPath(本地绝对目录，可执行文件固定
//     <InstallPath>\srt-win.exe)、Version、ExeSHA256(64 位 hex，与已验证 exe
//     哈希大小写不敏感一致)、Complete(DWORD==1，安装器最后写)。
//   - 所有依赖（Getenv / Registry / TrustVerifier）可注入；单测不访问真实 HKLM。
type (
	SrtWinResolver        = trust.SrtWinResolver
	ResolvedSrtWin        = trust.ResolvedSrtWin
	SrtWinSource          = trust.SrtWinSource
	SrtContract           = trust.SrtContract
	SrtRegistryReader     = trust.SrtRegistryReader
	SrtWinResolverOptions = trust.SrtWinResolverOptions
	DefaultSrtWinResolver = trust.DefaultSrtWinResolver
	ResolverError         = trust.ResolverError
)

const (
	SrtWinSourceRegistry = trust.SrtWinSourceRegistry
	SrtWinSourceLegacy   = trust.SrtWinSourceLegacy
	SrtWinSourceOverride = trust.SrtWinSourceOverride

	SrtRegistrySubkey        = trust.SrtRegistrySubkey
	SrtContractSchema        = trust.SrtContractSchema
	SrtExecutableName        = trust.SrtExecutableName
	DefaultLegacySrtWinPath  = trust.DefaultLegacySrtWinPath
	SandboxEnvSrtWinPath     = trust.EnvSrtWinPath
	SandboxEnvSrtWinOverride = trust.EnvSrtWinOverride

	ResolverCodeContractMissing     = trust.ResolverCodeContractMissing
	ResolverCodeContractIncomplete  = trust.ResolverCodeContractIncomplete
	ResolverCodeContractInvalid     = trust.ResolverCodeContractInvalid
	ResolverCodeInstallPathInvalid  = trust.ResolverCodeInstallPathInvalid
	ResolverCodeHashMismatch        = trust.ResolverCodeHashMismatch
	ResolverCodeOverridePathMissing = trust.ResolverCodeOverridePathMissing
	ResolverCodeRegistryReadFailed  = trust.ResolverCodeRegistryReadFailed
)

// NewDefaultSrtWinResolver 构造可注入的默认 resolver（生产用真实注册表/默认
// 信任验证器；测试注入 fake registry reader + fake trust verifier）。
func NewDefaultSrtWinResolver(opts SrtWinResolverOptions) *DefaultSrtWinResolver {
	return trust.NewSrtWinResolver(opts)
}

// NewPlatformSrtRegistryReader 返回平台机器级 srt 注册表契约读取器
// （Windows 显式 64 位视图；单测应注入 fake reader）。
func NewPlatformSrtRegistryReader() SrtRegistryReader {
	return trust.NewPlatformSrtRegistryReader()
}

// ResolverErrorCode 返回 resolver/trust/SID 结构化失败原因码（无明文路径/SID）。
func ResolverErrorCode(err error) string {
	return trust.ResolverErrorCode(err)
}
