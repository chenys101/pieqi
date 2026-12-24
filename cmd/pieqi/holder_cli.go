package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// runSandboxHolder 是 `pieqi sandbox-holder` 子命令入口：独立长驻 holder 进程，
// 仅阻塞等待 stdin 关闭（宿主退出/Close 时 EOF → 自行退出）。不加载 config/env，
// 不写任何文件；PID 供 doctor 探针 `--holder-pid/--held-by` 使用，与运行时 ACL
// holder（主进程 pid）作用域隔离。
func runSandboxHolder(args []string) int {
	return runSandboxHolderWith(args, os.Stdin, os.Stderr)
}

func runSandboxHolderWith(args []string, in io.Reader, errOut io.Writer) int {
	for _, a := range args {
		if strings.TrimSpace(a) != "" {
			fmt.Fprintln(errOut, "usage: pieqi sandbox-holder")
			return 2
		}
	}
	_, _ = io.Copy(io.Discard, in)
	return 0
}
