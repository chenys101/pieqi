// Package version 记录 sandboxd 独立 module 的版本与契约版本。
package version

import "github.com/chenys101/pieqi/sandboxd/contract"

const (
	// Version 是 sandboxd 制品版本（独立 tag sandboxd/vX.Y.Z；M5-1 不产制品、不打 tag）。
	Version = "0.1.0-dev"
	// ModulePath 是 sandboxd 独立 module 路径。
	ModulePath = "github.com/chenys101/pieqi/sandboxd"
)

// ContractVersion 返回当前 wire 契约主版本（单一来源 contract.ContractVersion）。
func ContractVersion() int {
	return contract.ContractVersion
}
