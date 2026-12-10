package core

import (
	"errors"
	"fmt"
	"strings"

	"pieqi/internal/model"
)

// readPlanDocForGate 关单/阶段闸读文档的唯一入口。
//
// 生产恒等于 (*RequirementStore).ReadPlanDoc；测试可在同包内替换并用 t.Cleanup 还原，
// 以稳定复现「文档存在但读取失败」这类在 CI / Windows 上无法用真实 IO 构造的分支
// （design §2.3）。只此一处缝，不在别处再开第二份「怎么读文档」的真相。
var readPlanDocForGate = func(s *RequirementStore, id, name string) (string, error) {
	return s.ReadPlanDoc(id, name)
}

// docACCountForGate 数出 requirement.md 里解析出的 AC 条数（与「导入验收项」同源）。
//
// 分档（intent U-5 / U-6）：
//   - 文档不存在（ErrPlanDocNotGenerated）→ 0, nil：合法历史状态，按容器需求放行；
//   - 存在但读取失败 → 0, err：关单侧 fail-closed，绝不静默归零；
//   - 否则 → ParseRequirementACs 的条数（含 deferred、含未挂 UC 的游离 AC）。
//
// 复用方：关单闸 checkMarkDoneGates 与阶段刷新（TK-02，仅在库内 0 条时读，
// 读失败按 0 + warn，状态机 best-effort）。两处拿到的都是同一个数。
func (s *RequirementStore) docACCountForGate(r *model.Requirement) (int, error) {
	md, err := readPlanDocForGate(s, r.ID, "requirement.md")
	if err != nil {
		if errors.Is(err, ErrPlanDocNotGenerated) {
			return 0, nil
		}
		return 0, fmt.Errorf("cannot read requirement.md: %w", err)
	}
	return len(ParseRequirementACs(md)), nil
}

// evidenceRatio 证据比例：分母 = 非 deferred AC 条数，分子 = 其中有证据的条数。
type evidenceRatio struct {
	Denominator int
	Numerator   int
	Missing     []string // 无证据的 AC id，按 req.Acceptance（≈文档）顺序
}

// evidenceRatioOf 复用 acHasEvidence（real / 人验 pass）作唯一判据，不新造分级。
// deferred 不进分母；全为 deferred → 分母 0，比例视为通过。
func evidenceRatioOf(r *model.Requirement) evidenceRatio {
	var out evidenceRatio
	if r == nil {
		return out
	}
	for _, ac := range r.Acceptance {
		if ac.Deferred {
			continue
		}
		out.Denominator++
		if acHasEvidence(ac) {
			out.Numerator++
		} else {
			out.Missing = append(out.Missing, ac.ID)
		}
	}
	return out
}

// formatMissingAC 缺证据 AC id 列表：最多前 10 条，其余「等 N 条」（intent U-9）。
func formatMissingAC(ids []string) string {
	const limit = 10
	if len(ids) == 0 {
		return "—"
	}
	if len(ids) <= limit {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s 等 %d 条", strings.Join(ids[:limit], ", "), len(ids))
}

// checkMarkDoneGates 关单两闸，顺序固定（design §3.1 / requirement §1）：
// 先文档对称校验，再证据比例；两者过完才轮到 DeriveRequirementOutcome / CanMarkDone 判 Issue 与红 AC。
//
// 顺序反了会把「文档有 AC、库里 0 条」当成 0/0 当成 100% 通过；所以对称校验必须在比例之前。
// 文档 I/O 必须在 Update 写锁之外（MarkDone 在调用本函数时未持锁）——Update 的 mutator 持写锁，
// 锁内再 Get / ReadPlanDoc 取读锁会自锁死（requirement_ac_import.go:145 有同款注释）。
func (s *RequirementStore) checkMarkDoneGates(r *model.Requirement) error {
	docAC, err := s.docACCountForGate(r)
	if err != nil {
		return err // 读失败 fail-closed：错误已带 requirement.md 路径与底层原因
	}
	// 闸① 对称校验：与拆票 checkACCoverage 对「计划有 AC、系统没 AC」给出同一结论。
	// 只拦「一条都没导入」；部分导入（len>0）交给拆票 coverage 闸，本闸不拦（AC-1.6）。
	if docAC > 0 && len(r.Acceptance) == 0 {
		return fmt.Errorf("acceptance_not_imported: requirement.md 有 %d 条 AC，库内 0 条，请先「导入验收项」再关单", docAC)
	}
	// 闸② 证据比例：阈值固定 100%（intent U-1）。分母 0（容器 / 全 deferred）视为通过。
	ratio := evidenceRatioOf(r)
	if ratio.Denominator > 0 && ratio.Numerator < ratio.Denominator {
		return fmt.Errorf("证据比例不足：%d/%d 条 AC 有证据（缺 %s）",
			ratio.Numerator, ratio.Denominator, formatMissingAC(ratio.Missing))
	}
	return nil
}
