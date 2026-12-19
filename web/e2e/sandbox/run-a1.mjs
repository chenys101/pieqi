#!/usr/bin/env node
// M3-1 A1 隔离真机 e2e 编排器（只启动隔离 harness + Playwright，不碰运行中的 pieqi）。
//
// 用法：
//   node web/e2e/sandbox/run-a1.mjs --build-web   # 临时构建 web/dist，结束删除
//   node web/e2e/sandbox/run-a1.mjs               # 已有 web/dist 时
//
// 行为：
//   1. 创建隔离临时目录 <repo>/.tmp-m3-1-e2e（数据根/Go 临时/可执行产物）；
//   2. 构建 cmd/pieqi-a1-e2e（GOTMPDIR 在临时目录内）并用 --data-root 启动；
//      监听 127.0.0.1:0 随机端口，解析首行 A1_HARNESS_READY；
//   3. 以 E2E_BASE_URL + E2E_A1_CONTROL_TOKEN + E2E_SANDBOX_A1=1 跑
//      Playwright --project=sandbox-a1（不拉起 :3100/:3101 夹具）；
//   4. 结束后清理活跃场景、停 harness、删除 .tmp-m3-1-e2e；
//      带 --build-web 时临时生成 web/dist 并在结束时删除（不在工作区保留产物）。
//
// 红线：绝不访问/重启运行中的 pieqi/3000；不使用真实 ~/.pieqi。

import { spawn, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, rmSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = dirname(fileURLToPath(import.meta.url))
const WEB_ROOT = resolve(HERE, '../..')
const REPO_ROOT = resolve(WEB_ROOT, '..')
const WIN = process.platform === 'win32'

const argv = process.argv.slice(2)
const flags = new Set(argv.filter((a) => a.startsWith('--')))
const passthrough = argv.filter((a) => !a.startsWith('--'))
const buildWeb = flags.has('--build-web')

const tempRoot = join(REPO_ROOT, '.tmp-m3-1-e2e')
const dataRoot = join(tempRoot, 'data')
const gotmp = join(tempRoot, 'gotmp')
const harnessExe = join(tempRoot, WIN ? 'pieqi-a1-e2e.exe' : 'pieqi-a1-e2e')
const webDist = join(WEB_ROOT, 'dist')

function log(msg) {
  console.log(`[a1-runner] ${msg}`)
}

function cleanupTemp() {
  try {
    rmSync(tempRoot, { recursive: true, force: true, maxRetries: 8, retryDelay: 150 })
  } catch (e) {
    console.error(`[a1-runner] failed to remove ${tempRoot}: ${e}`)
  }
}

let child = null
let ready = null

async function cleanupAllAndKill() {
  if (!child) return
  if (ready && ready.base_url) {
    try {
      await fetch(`${ready.base_url}/__a1/cleanup-all`, {
        method: 'POST',
        headers: { 'X-A1-Control-Token': ready.control_token },
      })
    } catch {
      // harness 可能已退出
    }
  }
  try {
    child.kill()
  } catch {
    // ignore
  }
  await new Promise((resolveExit) => {
    if (child.exitCode !== null || child.signalCode !== null) return resolveExit()
    const t = setTimeout(() => {
      try {
        child.kill('SIGKILL')
      } catch {
        // ignore
      }
      resolveExit()
    }, 2500)
    child.once('exit', () => {
      clearTimeout(t)
      resolveExit()
    })
  })
}

function buildGo() {
  mkdirSync(gotmp, { recursive: true })
  log(`building harness -> ${harnessExe}`)
  const r = spawnSync('go', ['build', '-o', harnessExe, './cmd/pieqi-a1-e2e'], {
    cwd: REPO_ROOT,
    stdio: 'inherit',
    env: { ...process.env, GOTMPDIR: gotmp },
    shell: WIN,
  })
  if (r.status !== 0) throw new Error(`go build failed with status ${r.status}`)
}

function buildFrontend() {
  log('building frontend (temporary web/dist; removed at end)')
  const r = spawnSync('npm', ['run', 'build'], {
    cwd: WEB_ROOT,
    stdio: 'inherit',
    shell: WIN,
  })
  if (r.status !== 0) throw new Error(`npm run build failed with status ${r.status}`)
  if (!existsSync(join(webDist, 'index.html'))) {
    throw new Error('web/dist/index.html not found after build')
  }
}

function startHarness() {
  return new Promise((resolveReady, rejectReady) => {
    log(`starting isolated harness on 127.0.0.1:0 (data-root=${dataRoot})`)
    child = spawn(harnessExe, ['--data-root', dataRoot, '--web-dist', webDist], {
      cwd: REPO_ROOT,
      env: { ...process.env, PIEQI_HOME: dataRoot },
      stdio: ['ignore', 'pipe', 'pipe'],
      windowsHide: true,
    })
    let buf = ''
    let settled = false
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      rejectReady(new Error(`harness did not become ready in 15s; stdout=${buf}`))
    }, 15_000)
    let errBuf = ''
    child.stderr.on('data', (d) => {
      errBuf += d.toString()
      if (errBuf.length > 8000) errBuf = errBuf.slice(-8000)
    })
    child.stdout.on('data', (d) => {
      buf += d.toString()
      const lines = buf.split(/\r?\n/)
      buf = lines.pop() ?? ''
      for (const line of lines) {
        if (!line.startsWith('A1_HARNESS_READY ')) continue
        if (settled) return
        settled = true
        clearTimeout(timer)
        try {
          const info = JSON.parse(line.slice('A1_HARNESS_READY '.length))
          if (Number(info.port) === 3000) throw new Error('harness reported forbidden port 3000')
          if (!String(info.base_url).startsWith('http://127.0.0.1:')) {
            throw new Error(`harness base_url is not loopback: ${info.base_url}`)
          }
          if (!info.web_dist_ready) throw new Error('harness web_dist_ready=false (frontend dist missing?)')
          const gotRoot = String(info.data_root).split(String.fromCharCode(92)).join('/').toLowerCase()
          const wantRoot = dataRoot.split(String.fromCharCode(92)).join('/').toLowerCase()
          if (gotRoot !== wantRoot) throw new Error(`harness data_root mismatch: ${info.data_root} vs ${dataRoot}`)
          ready = info
          resolveReady(info)
        } catch (e) {
          rejectReady(new Error(`invalid harness ready line: ${e}; line=${line}`))
        }
      }
    })
    child.once('exit', (code, signal) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      rejectReady(new Error(`harness exited early code=${code} signal=${signal}; stderr=${errBuf}`))
    })
  })
}

function runPlaywright(info) {
  log(`running Playwright sandbox-a1 against ${info.base_url}`)
  const r = spawnSync('npx', ['playwright', 'test', '--project=sandbox-a1', ...passthrough], {
    cwd: WEB_ROOT,
    stdio: 'inherit',
    shell: WIN,
    env: {
      ...process.env,
      E2E_SANDBOX_A1: '1',
      E2E_BASE_URL: info.base_url,
      E2E_A1_CONTROL_TOKEN: info.control_token,
    },
  })
  return r.status ?? 1
}

async function main() {
  cleanupTemp()
  mkdirSync(tempRoot, { recursive: true })
  mkdirSync(dataRoot, { recursive: true })

  try {
    buildGo()
    if (buildWeb || !existsSync(join(webDist, 'index.html'))) {
      buildFrontend()
    } else {
      log(`using existing frontend dist: ${webDist}`)
    }
    const info = await startHarness()
    log(`harness ready: base_url=${info.base_url} port=${info.port} data_root=${info.data_root} pid=${info.pid}`)
    const status = runPlaywright(info)
    await cleanupAllAndKill()
    if (buildWeb) {
      try {
        rmSync(webDist, { recursive: true, force: true, maxRetries: 5, retryDelay: 150 })
        log(`web/dist removed: ${!existsSync(webDist)}`)
      } catch (e) {
        console.error(`[a1-runner] failed to remove web/dist: ${e}`)
      }
    }
    cleanupTemp()
    log(`temp dir removed: ${!existsSync(tempRoot)} (${tempRoot})`)
    log(`playwright status=${status}`)
    process.exit(status)
  } catch (e) {
    await cleanupAllAndKill()
    if (buildWeb) {
      try {
        rmSync(webDist, { recursive: true, force: true, maxRetries: 5, retryDelay: 150 })
      } catch {
        // ignore
      }
    }
    cleanupTemp()
    console.error(`[a1-runner] FAILED: ${e?.stack || e}`)
    log(`cleanup: temp removed=${!existsSync(tempRoot)}, web/dist exists=${existsSync(webDist)}`)
    process.exit(1)
  }
}

main()
