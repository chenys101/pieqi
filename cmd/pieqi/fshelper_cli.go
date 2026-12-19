package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"pieqi/internal/sandbox"
)

// runFsHelper 是 `pieqi fs-helper` 子命令入口：独立进程只走 stdin/stdout 帧协议，
// 不加载 config、不读取 PIEQI_* 环境变量、不写运行时数据目录。
//
// 该子进程由宿主以最小 env + per-Attempt 受限令牌启动，只接受窄写接口；
// 所有失败/协议异常由 sandbox.FsHelperServer 结构化拒绝并 fail-closed。
func runFsHelper(args []string) int {
	return runFsHelperWith(args, os.Stdin, os.Stdout, os.Stderr, sandbox.NewFilesystemService())
}

func runFsHelperWith(args []string, in io.Reader, out, errOut io.Writer, svc sandbox.FilesystemService) int {
	for _, a := range args {
		if strings.TrimSpace(a) != "" {
			fmt.Fprintln(errOut, "usage: pieqi fs-helper")
			return 2
		}
	}
	srv := sandbox.NewFsHelperServer(svc)
	if err := srv.Serve(context.Background(), in, out); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}
