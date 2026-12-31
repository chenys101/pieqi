<script setup lang="ts">
// 员工记忆视图（员工 P1-A / TK-19 / AC-12.1 / AC-23.3）。
// 主张：这一屏只回答「这个员工现在记住了什么、哪一条该改」；
// 对话时间线、配置草稿、执行轨迹让路。一屏一个主操作（保存章节）。
import { computed, ref, watch } from 'vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Modal from '@/components/ui/Modal.vue'
import Textarea from '@/components/ui/Textarea.vue'
import { useNotificationStore } from '@/stores/notification'
import { ApiError } from '@/services/api/client'
import {
  applyBotMemoryImport,
  editBotMemorySection,
  exportBotMemory,
  getBotMemoryFile,
  listBotMemory,
  previewBotMemoryImport,
  searchBotMemory,
} from '@/services/api/bots'
import type { BotMemoryImportPayload } from '@/services/api/bots'
import type {
  BotDto,
  BotMemoryFileDetailDto,
  BotMemoryFileDto,
  BotMemoryImportPreviewDto,
  BotMemorySearchHitDto,
  BotMemorySectionDto,
} from '@/types/api'

const props = defineProps<{ bot: BotDto }>()
const notify = useNotificationStore()

// ---------- 文件列表 ----------
const files = ref<BotMemoryFileDto[]>([])
const empty = ref(false)
const listLoading = ref(true)
const listErr = ref('')
const selectedFile = ref('')

// ---------- 章节编辑 ----------
const fileDetail = ref<BotMemoryFileDetailDto | null>(null)
const fileLoading = ref(false)
const fileErr = ref('')
const heading = ref('')
const editor = ref('')
const saving = ref(false)
const saveErr = ref('')
const saveMsg = ref('')

// ---------- 关键词检索 ----------
const searchQuery = ref('')
const searchHits = ref<BotMemorySearchHitDto[]>([])
const searchDone = ref(false)
const searchLoading = ref(false)
const searchErr = ref('')

// ---------- 导入干跑 ----------
const importOpen = ref(false)
const importText = ref('')
const importSource = ref<'json' | 'zip'>('json')
const importZipBlob = ref<Blob | null>(null)
const importZipName = ref('')
const importBusy = ref(false)
const importErr = ref('')
const importPreview = ref<BotMemoryImportPreviewDto | null>(null)
const importApplied = ref('')
const importFileInput = ref<HTMLInputElement | null>(null)
let importPayload: BotMemoryImportPayload | null = null

let loadSeq = 0

function normalizeHeading(raw: string): string {
  return raw.trim().replace(/^#+/, '').trim()
}

function fileTag(f: BotMemoryFileDto): string {
  if (f.daily) return '每日笔记'
  if (f.name === 'SOUL.md') return '只由人工/模板写'
  if (f.name === 'PROFILE.md') return 'TEAM'
  if (f.name === 'MEMORY.md') return 'PERSONAL / TEAM'
  return f.tier
}

const sortedSections = computed<BotMemorySectionDto[]>(() => fileDetail.value?.sections ?? [])

const headingMatches = computed<BotMemorySectionDto[]>(() => {
  const want = normalizeHeading(heading.value)
  if (!want) return []
  return sortedSections.value.filter((s) => s.heading === want)
})

const headingHint = computed(() => {
  const want = normalizeHeading(heading.value)
  if (!want || sortedSections.value.length === 0) return ''
  if (headingMatches.value.length === 0) return '无匹配章节：保存会被拒绝，不会改写文件'
  if (headingMatches.value.length > 1) return `匹配 ${headingMatches.value.length} 处：保存将报歧义冲突并拒绝写入`
  return ''
})

const canSave = computed(
  () => !!selectedFile.value && !!fileDetail.value && sortedSections.value.length > 0 && !!normalizeHeading(heading.value) && !saving.value,
)

// ---------- 列表 / 文件加载 ----------
async function refreshListOnly(): Promise<void> {
  const r = await listBotMemory(props.bot.id)
  files.value = r.files ?? []
  empty.value = r.empty || files.value.length === 0
}

async function loadFile(name: string): Promise<void> {
  const seq = loadSeq
  fileLoading.value = true
  fileErr.value = ''
  saveErr.value = ''
  saveMsg.value = ''
  try {
    const d = await getBotMemoryFile(props.bot.id, name)
    if (seq !== loadSeq) return
    fileDetail.value = d
    if (d.sections.length > 0) {
      heading.value = d.sections[0].heading
      editor.value = d.sections[0].text
    } else {
      heading.value = ''
      editor.value = d.content
    }
  } catch (e) {
    if (seq !== loadSeq) return
    fileDetail.value = null
    fileErr.value = '读取记忆文件失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    if (seq === loadSeq) fileLoading.value = false
  }
}

async function loadList(preferFile?: string): Promise<void> {
  const seq = loadSeq
  listLoading.value = true
  listErr.value = ''
  try {
    const r = await listBotMemory(props.bot.id)
    if (seq !== loadSeq) return
    files.value = r.files ?? []
    empty.value = r.empty || files.value.length === 0
    if (empty.value) {
      selectedFile.value = ''
      fileDetail.value = null
      heading.value = ''
      editor.value = ''
      return
    }
    const want = preferFile || selectedFile.value
    const exists = !!want && files.value.some((f) => f.name === want)
    const next = exists ? want : (files.value.find((f) => f.name === 'SOUL.md')?.name ?? files.value[0].name)
    selectedFile.value = next
    await loadFile(next)
  } catch (e) {
    if (seq !== loadSeq) return
    files.value = []
    empty.value = false
    listErr.value = '记忆文件加载失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    if (seq === loadSeq) listLoading.value = false
  }
}

async function selectFile(name: string): Promise<void> {
  if (selectedFile.value === name && fileDetail.value) return
  selectedFile.value = name
  await loadFile(name)
  saveMsg.value = ''
}

// ---------- 章节编辑 ----------
function onHeadingInput(val: string): void {
  heading.value = val
  saveErr.value = ''
  saveMsg.value = ''
  const matches = sortedSections.value.filter((s) => s.heading === normalizeHeading(val))
  if (matches.length === 1) editor.value = matches[0].text
}

async function saveSection(): Promise<void> {
  const file = selectedFile.value
  const want = normalizeHeading(heading.value)
  if (!file || !want) return
  saving.value = true
  saveErr.value = ''
  saveMsg.value = ''
  try {
    const resp = await editBotMemorySection(props.bot.id, file, want, editor.value)
    // 保存后强制回读：与写入返回逐字一致才算成功（AC-12.1 saveThenGetEquals）。
    const back = await getBotMemoryFile(props.bot.id, file)
    if (back.content !== resp.content) {
      saveErr.value = '保存后回读不一致，文件可能已被外部修改，请重新加载'
      return
    }
    fileDetail.value = back
    heading.value = want
    const savedSection = back.sections.find((s) => s.heading === want)
    if (savedSection) editor.value = savedSection.text
    saveMsg.value = `已保存并回读一致（${file} · ## ${want}）`
    notify.success('章节已保存')
    await refreshListOnly()
  } catch (e) {
    if (e instanceof ApiError) {
      const code = String(e.body?.code ?? '')
      if (e.status === 409 || code === 'section_ambiguous') {
        saveErr.value = `歧义冲突：章节「## ${want}」匹配多处，已拒绝写入（原文件未改动）`
      } else if (code === 'section_not_found' || e.message.includes('section not found')) {
        saveErr.value = `无匹配章节：没有找到「## ${want}」，已拒绝写入（原文件未改动）`
      } else {
        saveErr.value = '保存失败：' + e.message
      }
    } else {
      saveErr.value = '保存失败：' + (e instanceof Error ? e.message : String(e))
    }
  } finally {
    saving.value = false
  }
}

// ---------- 检索 ----------
async function doSearch(): Promise<void> {
  const q = searchQuery.value.trim()
  searchErr.value = ''
  searchDone.value = false
  if (!q) {
    searchHits.value = []
    searchErr.value = '请输入关键词'
    return
  }
  searchLoading.value = true
  try {
    const r = await searchBotMemory(props.bot.id, q)
    searchHits.value = r.hits ?? []
    searchDone.value = true
  } catch (e) {
    searchHits.value = []
    searchErr.value = '检索失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    searchLoading.value = false
  }
}

async function openHit(hit: BotMemorySearchHitDto): Promise<void> {
  if (!files.value.some((f) => f.name === hit.file)) return
  await selectFile(hit.file)
}

// ---------- 导出 ----------
async function doExport(): Promise<void> {
  try {
    const { blob, filename } = await exportBotMemory(props.bot.id)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = filename || `bot-${props.bot.id}-memory.zip`
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    notify.success(`已导出 ${filename}`)
  } catch (e) {
    notify.error('导出失败：' + (e instanceof Error ? e.message : String(e)))
  }
}

// ---------- 导入干跑 ----------
function resetImport(): void {
  importText.value = ''
  importSource.value = 'json'
  importZipBlob.value = null
  importZipName.value = ''
  importErr.value = ''
  importPreview.value = null
  importApplied.value = ''
  importPayload = null
  if (importFileInput.value) importFileInput.value.value = ''
}

function openImport(): void {
  resetImport()
  importOpen.value = true
}

function invalidatePreview(): void {
  importPreview.value = null
  importApplied.value = ''
  importErr.value = ''
  importPayload = null
}

function onImportTextChange(v: string): void {
  importText.value = v
  importSource.value = 'json'
  importZipBlob.value = null
  importZipName.value = ''
  if (importFileInput.value) importFileInput.value.value = ''
  invalidatePreview()
}

async function onImportFileChange(e: Event): Promise<void> {
  const f = (e.target as HTMLInputElement).files?.[0]
  if (!f) return
  invalidatePreview()
  const lower = f.name.toLowerCase()
  if (lower.endsWith('.zip')) {
    importSource.value = 'zip'
    importZipBlob.value = f
    importZipName.value = f.name
    return
  }
  if (lower.endsWith('.json')) {
    try {
      importText.value = await f.text()
      importSource.value = 'json'
      importZipBlob.value = null
      importZipName.value = ''
    } catch (err) {
      importErr.value = '读取 JSON 文件失败：' + (err instanceof Error ? err.message : String(err))
    }
    return
  }
  importErr.value = '仅支持 .zip 或 .json 文件'
}

function buildImportPayload(): BotMemoryImportPayload {
  if (importSource.value === 'zip') {
    if (!importZipBlob.value) throw new Error('请选择 ZIP 文件')
    return importZipBlob.value
  }
  const text = importText.value.trim()
  if (!text) throw new Error('请填入 JSON 内容（{"files":[...]}）或选择 ZIP 文件')
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch (e) {
    throw new Error('JSON 解析失败：' + (e instanceof Error ? e.message : String(e)))
  }
  if (parsed === null || typeof parsed !== 'object') {
    throw new Error('JSON 需为对象或数组')
  }
  return parsed as BotMemoryImportPayload
}

async function previewImport(): Promise<void> {
  importBusy.value = true
  importErr.value = ''
  importApplied.value = ''
  try {
    const payload = buildImportPayload()
    importPayload = payload
    importPreview.value = await previewBotMemoryImport(props.bot.id, payload)
  } catch (e) {
    importPreview.value = null
    importPayload = null
    importErr.value = '导入干跑失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    importBusy.value = false
  }
}

async function applyImport(): Promise<void> {
  if (!importPayload || !importPreview.value) return
  importBusy.value = true
  importErr.value = ''
  importApplied.value = ''
  try {
    const res = await applyBotMemoryImport(props.bot.id, importPayload)
    importApplied.value = `已应用：写入 ${res.applied.length} 个文件${res.applied.length ? '（' + res.applied.join('、') + '）' : ''}`
    importPreview.value = {
      bot_id: res.bot_id,
      files: res.files,
      counts: res.counts,
      would_write: 0,
    }
    notify.success('记忆导入已应用')
    const seq = loadSeq
    await refreshListOnly()
    if (seq !== loadSeq) return
    if (selectedFile.value && files.value.some((f) => f.name === selectedFile.value)) {
      await loadFile(selectedFile.value)
    }
  } catch (e) {
    importErr.value = '导入应用失败：' + (e instanceof Error ? e.message : String(e))
  } finally {
    importBusy.value = false
  }
}

function actionLabel(action: string): string {
  switch (action) {
    case 'create':
      return '新建'
    case 'update':
      return '覆盖'
    case 'skip':
      return '跳过'
    default:
      return action
  }
}

function actionClass(action: string): string {
  switch (action) {
    case 'create':
      return 'bg-success/10 text-success'
    case 'update':
      return 'bg-warning/10 text-warning'
    default:
      return 'bg-surface-muted text-text-tertiary'
  }
}

function reasonLabel(reason?: string): string {
  switch (reason) {
    case 'unchanged':
      return '内容相同'
    case 'duplicate':
      return '重复条目'
    case 'unsupported_path':
      return '路径不支持'
    case 'empty_name':
      return '文件名为空'
    case 'read_error':
      return '读取失败'
    default:
      return reason || ''
  }
}

// ---------- 生命周期 ----------
function resetForBot(): void {
  files.value = []
  empty.value = false
  listLoading.value = true
  listErr.value = ''
  selectedFile.value = ''
  fileDetail.value = null
  fileLoading.value = false
  fileErr.value = ''
  heading.value = ''
  editor.value = ''
  saving.value = false
  saveErr.value = ''
  saveMsg.value = ''
  searchQuery.value = ''
  searchHits.value = []
  searchDone.value = false
  searchLoading.value = false
  searchErr.value = ''
  importOpen.value = false
  resetImport()
}

watch(
  () => props.bot.id,
  () => {
    const seq = ++loadSeq
    resetForBot()
    void (async () => {
      if (seq !== loadSeq) return
      await loadList()
    })()
  },
  { immediate: true },
)
</script>

<template>
  <div class="flex flex-col gap-3.5">
    <div class="flex flex-wrap items-center gap-2">
      <h2 class="text-[13px] font-bold text-text">记忆</h2>
      <span class="text-[11px] text-text-tertiary">按 ## 章节编辑；多匹配 / 无匹配拒绝写入</span>
      <span class="flex-1" />
      <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" :disabled="empty || listLoading" data-testid="mem-export" @click="doExport">
        导出 ZIP
      </Button>
      <Button size="sm" variant="ghost" class="!px-2 !py-1 !text-[11px]" data-testid="mem-import-open" @click="openImport">导入干跑</Button>
    </div>

    <div class="grid items-start gap-4 min-[821px]:grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)]">
      <!-- 左：文件列表 + 检索 -->
      <div class="flex min-w-0 flex-col gap-3.5">
        <div class="flex flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="flex items-center text-[13px] font-bold text-text">
            记忆文件
            <span class="flex-1" />
            <span class="text-[11px] font-normal text-text-tertiary">{{ files.length }} 个</span>
          </h2>
          <p v-if="listLoading" class="text-[11px] text-text-tertiary">加载记忆文件…</p>
          <p v-else-if="listErr" class="text-[11px] text-error" data-testid="mem-list-err">{{ listErr }}</p>
          <div
            v-else-if="empty"
            class="rounded-md border border-dashed border-border px-3 py-5 text-center text-[11px] text-text-tertiary"
            data-testid="memory-empty"
          >
            还没有记忆文件。<br />对话沉淀或导入后会出现在这里。
          </div>
          <div v-else class="flex flex-col gap-1" data-testid="memory-files">
            <button
              v-for="f in files"
              :key="f.name"
              type="button"
              class="flex w-full items-center gap-2 rounded-md border px-3 py-2 text-left text-[13px] transition-colors"
              :class="selectedFile === f.name ? 'border-accent bg-accent/5 text-text' : 'border-border-subtle bg-surface text-text hover:bg-surface-subtle'"
              data-testid="mem-file-row"
              :data-file="f.name"
              @click="selectFile(f.name)"
            >
              <span class="truncate font-mono text-[11px]">{{ f.name }}</span>
              <span class="flex-1" />
              <span class="shrink-0 text-[11px] text-text-tertiary">{{ fileTag(f) }}</span>
            </button>
          </div>
          <p v-if="fileErr" class="text-[11px] text-error" data-testid="mem-file-err">{{ fileErr }}</p>
        </div>

        <div class="flex flex-col gap-2 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
          <h2 class="text-[13px] font-bold text-text">关键词检索</h2>
          <form class="flex items-center gap-2" @submit.prevent="doSearch">
            <Input
              v-model="searchQuery"
              size="sm"
              class="!px-2 !text-[13px]"
              placeholder="文件名 + 行号 + 80 字片段 + 相关度"
              aria-label="记忆关键词检索"
              data-testid="mem-search-input"
            />
            <Button type="submit" size="sm" class="!px-2 !py-1 !text-[11px]" :loading="searchLoading" data-testid="mem-search-btn">检索</Button>
          </form>
          <p v-if="searchErr" class="text-[11px] text-error" data-testid="mem-search-err">{{ searchErr }}</p>
          <p
            v-else-if="searchDone && searchHits.length === 0"
            class="text-[11px] text-text-tertiary"
            data-testid="mem-search-empty"
          >
            无命中：没有包含该关键词的记忆片段。
          </p>
          <div v-else-if="searchHits.length" class="flex flex-col gap-1.5" data-testid="mem-search-results">
            <button
              v-for="(hit, i) in searchHits"
              :key="`${hit.file}:${hit.line}:${i}`"
              type="button"
              class="flex flex-col gap-1 rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-left hover:bg-surface-muted"
              data-testid="mem-search-hit"
              @click="openHit(hit)"
            >
              <span class="flex items-center gap-2 text-[11px] text-text-tertiary">
                <span class="font-mono">{{ hit.file }}:{{ hit.line }}</span>
                <span class="flex-1" />
                <span>相关度 {{ hit.score }}</span>
              </span>
              <span class="break-words text-[13px] text-text-secondary">{{ hit.snippet }}</span>
            </button>
          </div>
        </div>
      </div>

      <!-- 右：章节编辑 -->
      <div class="flex min-w-0 flex-col gap-2.5 rounded-lg border border-border-subtle bg-surface p-4 shadow-xs">
        <h2 class="flex items-center gap-2 text-[13px] font-bold text-text">
          章节编辑
          <span class="flex-1" />
          <span class="font-mono text-[11px] font-normal text-text-tertiary" data-testid="mem-file-label">
            {{ selectedFile || '未选择文件' }}
          </span>
        </h2>

        <div
          v-if="!selectedFile && !listLoading && !listErr"
          class="rounded-md border border-dashed border-border px-3 py-5 text-center text-[11px] text-text-tertiary"
          data-testid="mem-editor-empty"
        >
          还没有可编辑的记忆文件。
        </div>

        <template v-else-if="selectedFile">
          <p v-if="fileLoading" class="text-[11px] text-text-tertiary">读取文件中…</p>
          <template v-else-if="fileDetail">
            <p
              v-if="sortedSections.length === 0"
              class="rounded-md bg-surface-subtle px-3 py-2 text-[11px] text-text-tertiary"
              data-testid="mem-no-sections"
            >
              该文件没有 ## 章节（每日笔记只追加），仅展示全文。
            </p>
            <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
              按 ## 标题定位（多匹配 / 无匹配会报歧义冲突并拒绝写入）
              <Input
                :model-value="heading"
                size="sm"
                class="!px-2 !text-[13px]"
                list="mem-heading-list"
                placeholder="章节标题（如：人设 / 职责）"
                aria-label="章节标题"
                :disabled="sortedSections.length === 0"
                data-testid="mem-heading"
                @update:model-value="onHeadingInput"
              />
              <datalist id="mem-heading-list">
                <option v-for="(s, i) in sortedSections" :key="`${s.heading}:${i}`" :value="s.heading" />
              </datalist>
            </label>
            <p v-if="headingHint" class="text-[11px] text-warning" data-testid="mem-heading-hint">{{ headingHint }}</p>
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-[11px] text-text-tertiary">文件章节：</span>
              <button
                v-for="(s, i) in sortedSections"
                :key="`${s.heading}:${i}`"
                type="button"
                class="rounded-full border border-border px-2 py-0 leading-[18px] text-[11px] text-text-secondary hover:bg-surface-muted"
                data-testid="mem-section-chip"
                :data-heading="s.heading"
                @click="onHeadingInput(s.heading)"
              >
                ## {{ s.heading }}
              </button>
              <span v-if="sortedSections.length === 0" class="text-[11px] text-text-tertiary">无</span>
            </div>
            <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
              章节内容（含 ## 标题行）
              <Textarea
                v-model="editor"
                :rows="12"
                class="!text-[13px]"
                aria-label="章节内容"
                data-testid="mem-editor"
              />
            </label>
            <p v-if="saveErr" class="text-[13px] text-error" data-testid="mem-error">{{ saveErr }}</p>
            <p v-if="saveMsg" class="text-[11px] text-success" data-testid="mem-save-msg">{{ saveMsg }}</p>
            <div class="flex items-center gap-2">
              <span class="text-[11px] text-text-tertiary">保存只改该章节，其余章节不动。</span>
              <span class="flex-1" />
              <Button
                variant="primary"
                class="!px-3 !py-2 !text-[13px]"
                :loading="saving"
                :disabled="!canSave"
                data-testid="mem-save"
                @click="saveSection"
              >
                保存章节
              </Button>
            </div>
          </template>
        </template>
      </div>
    </div>

    <Modal :open="importOpen" title="导入干跑（未确认不写文件）" @close="importOpen = false">
      <div class="flex flex-col gap-3" data-testid="mem-import-modal">
        <p class="text-[13px] text-text-secondary">
          先干跑分类为 新建 / 覆盖 / 跳过（不写任何文件）；确认后才会原子应用。
        </p>
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          导入 JSON（{"files":[{"name":"SOUL.md","content":"## 人设\n..."}]}）
          <Textarea
            :model-value="importText"
            :rows="6"
            placeholder='{"files":[{"name":"SOUL.md","content":"## 人设\n..."}]}'
            aria-label="导入 JSON"
            data-testid="mem-import-payload"
            @update:model-value="onImportTextChange"
          />
        </label>
        <label class="flex flex-col gap-1 text-[11px] font-semibold text-text-secondary">
          或选择 ZIP / JSON 文件
          <input
            ref="importFileInput"
            type="file"
            accept=".zip,.json"
            class="text-[11px] text-text-secondary"
            data-testid="mem-import-file"
            @change="onImportFileChange"
          />
        </label>
        <p v-if="importZipName" class="text-[11px] text-text-tertiary" data-testid="mem-import-file-name">
          已选择 ZIP：<span class="font-mono">{{ importZipName }}</span>
        </p>
        <p v-if="importErr" class="text-[13px] text-error" data-testid="mem-import-err">{{ importErr }}</p>

        <div v-if="importPreview" class="flex flex-col gap-2" data-testid="mem-import-preview">
          <div class="flex flex-wrap items-center gap-2 text-[11px]" data-testid="mem-import-counts">
            <span class="rounded-full bg-success/10 px-2 py-0.5 text-success">新建 {{ importPreview.counts.create ?? 0 }}</span>
            <span class="rounded-full bg-warning/10 px-2 py-0.5 text-warning">覆盖 {{ importPreview.counts.update ?? 0 }}</span>
            <span class="rounded-full bg-surface-muted px-2 py-0.5 text-text-tertiary">跳过 {{ importPreview.counts.skip ?? 0 }}</span>
          </div>
          <div class="flex flex-col gap-1.5" data-testid="mem-import-preview-list">
            <div
              v-for="(it, i) in importPreview.files"
              :key="`${it.name}:${i}`"
              class="flex items-center gap-2 rounded-md border border-border-subtle bg-surface-subtle px-3 py-2 text-[13px]"
              data-testid="mem-import-item"
              :data-action="it.action"
            >
              <span class="rounded-full px-2 py-0.5 text-[11px]" :class="actionClass(it.action)">
                {{ actionLabel(it.action) }}
              </span>
              <span class="truncate font-mono text-[11px]">{{ it.name || '(空文件名)' }}</span>
              <span class="flex-1" />
              <span class="shrink-0 text-[11px] text-text-tertiary">
                {{ it.chars }} 字<template v-if="it.reason"> · {{ reasonLabel(it.reason) }}</template>
              </span>
            </div>
          </div>
        </div>

        <p v-if="importApplied" class="text-[13px] text-success" data-testid="mem-import-applied">{{ importApplied }}</p>

        <div class="flex justify-end gap-2">
          <Button variant="ghost" data-testid="mem-import-close" @click="importOpen = false">关闭</Button>
          <Button
            :loading="importBusy"
            data-testid="mem-import-preview-btn"
            @click="previewImport"
          >
            干跑预览
          </Button>
          <Button
            variant="primary"
            :loading="importBusy"
            :disabled="!importPreview || importPreview.would_write === 0"
            data-testid="mem-import-apply"
            @click="applyImport"
          >
            确认应用{{ importPreview ? `（写入 ${importPreview.would_write} 个）` : '' }}
          </Button>
        </div>
      </div>
    </Modal>
  </div>
</template>
