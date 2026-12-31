package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ConflictMarkerHit 一处未清理的合并冲突标记。
type ConflictMarkerHit struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Marker string `json:"marker"`
	Text   string `json:"text"`
}

// ScanConflictMarkers 扫描文本里的冲突标记（行首匹配）。
// 判据：`<<<<<<<` / `=======`（整行）/ `>>>>>>>`，命中即 FAIL。
func ScanConflictMarkers(content string) []ConflictMarkerHit {
	var hits []ConflictMarkerHit
	for i, raw := range strings.Split(content, "\n") {
		line := strings.TrimRight(raw, "\r")
		trim := strings.TrimSpace(line)
		marker := ""
		switch {
		case strings.HasPrefix(trim, "<<<<<<<"):
			marker = "<<<<<<<"
		case trim == "=======":
			marker = "======="
		case strings.HasPrefix(trim, ">>>>>>>"):
			marker = ">>>>>>>"
		}
		if marker != "" {
			hits = append(hits, ConflictMarkerHit{Line: i + 1, Marker: marker, Text: line})
		}
	}
	return hits
}

// ScanConflictMarkersInDir 递归扫描工作树（跳过 .git / node_modules / build）。
func ScanConflictMarkersInDir(root string) []ConflictMarkerHit {
	var hits []ConflictMarkerHit
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "build" || name == ".gotmp" {
				return filepath.SkipDir
			}
			return nil
		}
		st, serr := d.Info()
		if serr != nil || st.Size() > 2<<20 {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		for _, h := range ScanConflictMarkers(string(raw)) {
			h.File = filepath.ToSlash(rel)
			hits = append(hits, h)
		}
		return nil
	})
	return hits
}

// CheckConflictMarkersInDir 目录扫描入口：命中返回带文件/行号的错误。
func CheckConflictMarkersInDir(root string) error {
	hits := ScanConflictMarkersInDir(root)
	if len(hits) == 0 {
		return nil
	}
	return conflictHitsError(hits)
}

// CheckConflictMarkersInRef 扫描某个 git ref 的文件树（合并入口用）。
func CheckConflictMarkersInRef(ctx context.Context, repoPath, ref string) error {
	repoPath = strings.TrimSpace(repoPath)
	ref = strings.TrimSpace(ref)
	if repoPath == "" || ref == "" {
		return nil
	}
	out, err := runGit(ctx, repoPath, "grep", "-n", "-I", "-E", "^(<<<<<<<|=======$|>>>>>>>)", ref, "--", ".")
	if err != nil {
		// git grep 无命中返回 1；其它错误不在这里判死，交给调用方既有路径。
		if strings.TrimSpace(out) == "" {
			return nil
		}
	}
	var hits []ConflictMarkerHit
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) < 3 {
			continue
		}
		refFile := strings.TrimPrefix(parts[0], ref+":")
		hits = append(hits, ConflictMarkerHit{File: refFile, Line: 0, Marker: "conflict", Text: strings.TrimSpace(parts[2])})
	}
	if len(hits) == 0 {
		return nil
	}
	return conflictHitsError(hits)
}

func conflictHitsError(hits []ConflictMarkerHit) error {
	var lines []string
	for _, h := range hits {
		lines = append(lines, fmt.Sprintf("%s:%d %s", h.File, h.Line, strings.TrimSpace(h.Text)))
	}
	return fmt.Errorf("conflict marker found（%d 处）：%s", len(hits), strings.Join(lines, "; "))
}
