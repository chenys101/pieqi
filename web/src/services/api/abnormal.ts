// 异常任务 API（员工 P1-D / TK-15；AC-25.2）。
// 只消费后端 /api/abnormal-tasks：列表只含卡死 / 孤儿；软停保留条目并转
// 「已请求软停」禁用态，强停 / 回收后条目从列表移除。

import { request } from './client'
import type {
  AbnormalActionResultDto,
  AbnormalBatchDisposeResultDto,
  AbnormalTaskDto,
  AbnormalTasksResponseDto,
} from '@/types/api'

export type {
  AbnormalActionResultDto,
  AbnormalBatchDisposeResultDto,
  AbnormalBatchItemResultDto,
  AbnormalTaskDto,
} from '@/types/api'

/** GET /api/abnormal-tasks：只列卡死 / 孤儿（正常 running 不进入列表） */
export async function listAbnormalTasks(): Promise<AbnormalTaskDto[]> {
  const r = await request<AbnormalTasksResponseDto>('/abnormal-tasks', { quiet401: true })
  return r.abnormal_tasks ?? r.items ?? []
}

/** POST /api/abnormal-tasks/:id/soft-stop：记录软停请求，条目保留为已请求软停禁用态 */
export async function softStopAbnormalTask(id: string): Promise<AbnormalActionResultDto> {
  return request<AbnormalActionResultDto>(`/abnormal-tasks/${encodeURIComponent(id)}/soft-stop`, {
    method: 'POST',
  })
}

/** POST /api/abnormal-tasks/:id/hard-stop：强停（cancelled 终态并从异常列表移除） */
export async function hardStopAbnormalTask(id: string): Promise<AbnormalActionResultDto> {
  return request<AbnormalActionResultDto>(`/abnormal-tasks/${encodeURIComponent(id)}/hard-stop`, {
    method: 'POST',
  })
}

/** POST /api/abnormal-tasks/:id/recycle：回收孤儿（failed 终态并清理会话） */
export async function recycleAbnormalTask(id: string): Promise<AbnormalActionResultDto> {
  return request<AbnormalActionResultDto>(`/abnormal-tasks/${encodeURIComponent(id)}/recycle`, {
    method: 'POST',
  })
}

/** POST /api/abnormal-tasks/batch-dispose：默认卡死→软停、孤儿→回收，返回剩余列表 */
export async function batchDisposeAbnormalTasks(ids: string[]): Promise<AbnormalBatchDisposeResultDto> {
  return request<AbnormalBatchDisposeResultDto>('/abnormal-tasks/batch-dispose', {
    method: 'POST',
    body: { ids },
  })
}
