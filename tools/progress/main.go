// Command progress 在本机网页里实时显示开发进度。
//
// 进度来自各个工作树里的 docs/roadmap.md，main 分支里的那份决定是否已合并。
package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	addr    = "127.0.0.1:5190"
	roadmap = "docs/roadmap.md"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))

type step struct {
	Text string
	Done bool
}

type task struct {
	ID, Title, State string
	Steps            []step
}

func (t task) Done() int {
	n := 0
	for _, s := range t.Steps {
		if s.Done {
			n++
		}
	}
	return n
}

func (t task) complete() bool { return len(t.Steps) > 0 && t.Done() == len(t.Steps) }

type stage struct {
	Title string
	Tasks []task
}

const (
	stateTodo   = "未开始"
	stateDoing  = "进行中"
	stateReview = "待合并"
	stateMerged = "已合并"
)

var taskTitle = regexp.MustCompile(`^### (\d+\.\d+) (.+)$`)

func parse(text string) []stage {
	var stages []stage
	inTask := false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if title, ok := strings.CutPrefix(line, "## "); ok {
			stages = append(stages, stage{Title: title})
			inTask = false
			continue
		}
		if len(stages) == 0 {
			continue
		}
		s := &stages[len(stages)-1]
		if m := taskTitle.FindStringSubmatch(line); m != nil {
			s.Tasks = append(s.Tasks, task{ID: m[1], Title: m[2]})
			inTask = true
			continue
		}
		if !inTask {
			continue
		}
		t := &s.Tasks[len(s.Tasks)-1]
		if text, ok := strings.CutPrefix(line, "- [x] "); ok {
			t.Steps = append(t.Steps, step{text, true})
		} else if text, ok := strings.CutPrefix(line, "- [ ] "); ok {
			t.Steps = append(t.Steps, step{text, false})
		}
	}
	return stages
}

// merge 以 base 的顺序为准，每个小节取各工作树里进展最多的一份。
func merge(base, main []stage, copies [][]stage) []stage {
	mainTasks := byID(main)
	for i := range base {
		for j := range base[i].Tasks {
			t := &base[i].Tasks[j]
			if m, ok := mainTasks[t.ID]; ok && m.complete() {
				m.State = stateMerged
				*t = m
				continue
			}
			for _, c := range copies {
				if other, ok := byID(c)[t.ID]; ok && other.Done() > t.Done() {
					*t = other
				}
			}
			switch {
			case t.complete():
				t.State = stateReview
			case t.Done() > 0:
				t.State = stateDoing
			default:
				t.State = stateTodo
			}
		}
	}
	return base
}

func byID(stages []stage) map[string]task {
	tasks := map[string]task{}
	for _, s := range stages {
		for _, t := range s.Tasks {
			tasks[t.ID] = t
		}
	}
	return tasks
}

type changedFile struct {
	Name string
	Time time.Time
}

type worktree struct {
	Branch, Commit string
	Changed        int
	Recent         []changedFile
}

type view struct {
	Stages      []stage
	Worktrees   []worktree
	Done, Total int
	Current     *task
}

func git(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func load(root string) (view, error) {
	text, err := os.ReadFile(filepath.Join(root, roadmap))
	if err != nil {
		return view{}, err
	}
	var v view
	var copies [][]stage
	for block := range strings.SplitSeq(git(root, "worktree", "list", "--porcelain"), "\n\n") {
		var dir, branch string
		for line := range strings.Lines(block) {
			line = strings.TrimSpace(line)
			if s, ok := strings.CutPrefix(line, "worktree "); ok {
				dir = s
			} else if s, ok := strings.CutPrefix(line, "branch refs/heads/"); ok {
				branch = s
			}
		}
		if dir == "" || branch == "" {
			continue
		}
		if text, err := os.ReadFile(filepath.Join(dir, roadmap)); err == nil {
			copies = append(copies, parse(string(text)))
		}
		if w := inspect(dir, branch); branch != "main" || w.Changed > 0 {
			v.Worktrees = append(v.Worktrees, w)
		}
	}

	v.Stages = merge(parse(string(text)), parse(git(root, "show", "main:"+roadmap)), copies)
	for i := range v.Stages {
		for j := range v.Stages[i].Tasks {
			t := &v.Stages[i].Tasks[j]
			v.Done += t.Done()
			v.Total += len(t.Steps)
			if v.Current == nil && t.State != stateMerged {
				v.Current = t
			}
		}
	}
	return v, nil
}

func inspect(dir, branch string) worktree {
	w := worktree{Branch: branch, Commit: strings.TrimSpace(git(dir, "log", "-1", "--format=%s"))}
	// -z 不转义中文文件名；ls-files 只列改过和新增的文件。
	for name := range strings.SplitSeq(git(dir, "ls-files", "-z", "--modified", "--others", "--exclude-standard"), "\x00") {
		if name == "" {
			continue
		}
		w.Changed++
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil {
			w.Recent = append(w.Recent, changedFile{name, info.ModTime()})
		}
	}
	slices.SortFunc(w.Recent, func(a, b changedFile) int { return b.Time.Compare(a.Time) })
	w.Recent = w.Recent[:min(len(w.Recent), 6)]
	return w
}

func main() {
	root := strings.TrimSpace(git(".", "rev-parse", "--show-toplevel"))
	if root == "" {
		fmt.Fprintln(os.Stderr, "请在仓库里运行 make progress")
		os.Exit(1)
	}
	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		v, err := load(root)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var buf bytes.Buffer
		if err := page.Execute(&buf, v); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = buf.WriteTo(w)
	})
	fmt.Println("开发进度：http://" + addr)
	if err := http.ListenAndServe(addr, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
