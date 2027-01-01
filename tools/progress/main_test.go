package main

import (
	"os"
	"testing"
)

const sample = "# 标题\n- [x] 不算\n## 阶段 0\n### 0.1 甲\n- [x] a\n- [ ] b\n### 0.2 乙\n- [ ] c\n"

func TestMergeStates(t *testing.T) {
	merged := "## 阶段 0\n### 0.1 甲\n- [x] a\n- [x] b\n"
	ahead := "## 阶段 0\n### 0.2 乙\n- [x] c\n"

	got := merge(parse(sample), nil, nil)[0].Tasks
	if got[0].State != stateDoing || got[1].State != stateTodo {
		t.Fatalf("只有当前工作树: %+v", got)
	}
	got = merge(parse(sample), parse(merged), [][]stage{parse(ahead)})[0].Tasks
	if got[0].State != stateMerged || got[1].State != stateReview {
		t.Fatalf("main 已合并、另一工作树已完成: %+v", got)
	}
}

// 路线图写错格式时，进度页会悄悄漏掉内容，这里提前发现。
func TestRoadmapFormat(t *testing.T) {
	text, err := os.ReadFile("../../" + roadmap)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, s := range parse(string(text)) {
		if len(s.Tasks) == 0 {
			t.Errorf("%s 没有小节", s.Title)
		}
		for _, task := range s.Tasks {
			if len(task.Steps) == 0 || seen[task.ID] {
				t.Errorf("%s 没有步骤或编号重复", task.ID)
			}
			seen[task.ID] = true
		}
	}
	if len(seen) == 0 {
		t.Fatal("没有解析到任何小节")
	}
}
