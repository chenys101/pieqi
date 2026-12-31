# 验收报告：<范围 / 需求 / 票号>

> 必填结构由 `web/e2e/ac-audit/static.mjs` 的 `auditAcceptanceReport()` 机检：
> `node web/e2e/ac-audit/static-cli.mjs --report <本文件>`（退出码 0=PASS，1=缺必填结构）。
> 复用 ac-audit 规则 7 口径：改前红必须有原始输出，不能只写结论词。

## 1. 真实页 vs 原型指标表

| 指标 | 原型（oracle 来源与 commit） | 真实页实测 | 判据 |
|---|---|---|---|
| <指标名> | <值> | <值> | PASS / FAIL |

## 2. 改前红

命令：

```bash
<可复制的命令>
```

原始输出：

```text
<贴原始 FAIL 输出；必须含具体偏差数字或断言行>
```

## 3. 改后绿

命令：

```bash
<可复制的命令>
```

原始输出：

```text
<贴原始 PASS 输出>
```

## 4. 未验证 / 未解决

- <明确写「未验证」与原因；不得写成 PASS>
