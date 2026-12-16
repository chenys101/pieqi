// Command sandboxd 是 M5-1 的最小入口骨架：仅提供版本/能力查询占位。
//
// 本票不实现每用户后台常驻进程、命名管道控制面、DACL/对端令牌、
// ACL 物化或安装器（分别留 M5-2a/M5-2b/M5-3）。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/chenys101/pieqi/sandboxd/contract"
	"github.com/chenys101/pieqi/sandboxd/version"
)

type capabilityInfo struct {
	Version  string                 `json:"version"`
	Module   string                 `json:"module"`
	Contract int                    `json:"contract_version"`
	Profile  contract.ServerProfile `json:"profile"`
	Daemon   bool                   `json:"daemon_implemented"`
}

func main() {
	showVersion := flag.Bool("version", false, "print sandboxd version")
	showCapabilities := flag.Bool("capabilities", false, "print versioned contract capability profile as JSON")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "sandboxd: unexpected arguments %v\n", flag.Args())
		flag.Usage()
		os.Exit(2)
	}
	switch {
	case *showVersion:
		fmt.Printf("sandboxd %s (contract %d)\n", version.Version, version.ContractVersion())
	case *showCapabilities:
		info := capabilityInfo{
			Version:  version.Version,
			Module:   version.ModulePath,
			Contract: version.ContractVersion(),
			Profile: contract.ServerProfile{
				Versions: contract.VersionRange{Min: contract.ContractVersion, Max: contract.ContractVersion},
				Features: nil,
				Backend:  "unimplemented",
			},
			Daemon: false,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(info); err != nil {
			fmt.Fprintf(os.Stderr, "sandboxd: encode capabilities: %v\n", err)
			os.Exit(1)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}
