package sandbox

import "runtime"

func runtimeIsWindows() bool { return runtime.GOOS == "windows" }
