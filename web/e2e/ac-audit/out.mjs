// 审计结果落点：系统临时目录，不往仓库里写一次性产物。
// 静态 CLI 与动态 spec 共用同一个路径；可用 AC_AUDIT_OUT 覆盖。

import { tmpdir } from 'node:os'
import { join } from 'node:path'

export const OUT_PATH = process.env.AC_AUDIT_OUT || join(tmpdir(), 'pieqi-ac-audit-results.json')
