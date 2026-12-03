//go:build windows

package proc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRevealPicksVerb 覆盖「目录用 open、文件用 explore」的分支判定。
//
// 这里把 shellExec 换成假的，所以测试**不会**真的弹出资源管理器窗口。
func TestRevealPicksVerb(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	var got []string
	orig := shellExec
	shellExec = func(verb, target string) error {
		got = append(got, verb+"|"+target)
		return nil
	}
	defer func() { shellExec = orig }()

	if err := Reveal(dir); err != nil {
		t.Fatalf("Reveal(目录) 出错: %v", err)
	}
	if len(got) != 1 || got[0] != "open|"+dir {
		t.Fatalf("目录应当用 open 打开，实际: %v", got)
	}

	got = nil
	if err := Reveal(file); err != nil {
		t.Fatalf("Reveal(文件) 出错: %v", err)
	}
	if len(got) != 1 || got[0] != "explore|"+file {
		t.Fatalf("文件应当用 explore 定位，实际: %v", got)
	}
}

// TestRevealMissingPath 路径不存在时必须返回明确错误，
// 否则前端只能显示「点了没反应」。
func TestRevealMissingPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-dir-9f3a")
	err := Reveal(missing)
	if err == nil {
		t.Fatal("路径不存在时应当返回错误")
	}
	if !strings.Contains(err.Error(), "路径不存在") {
		t.Fatalf("错误信息应当说明路径不存在，实际: %v", err)
	}
}

// TestRevealPropagatesShellError shell 调用失败时错误要传出去。
func TestRevealPropagatesShellError(t *testing.T) {
	orig := shellExec
	shellExec = func(verb, target string) error {
		return errShell
	}
	defer func() { shellExec = orig }()

	err := Reveal(t.TempDir())
	if err == nil {
		t.Fatal("shell 调用失败时应当返回错误")
	}
	if !strings.Contains(err.Error(), "shell 炸了") {
		t.Fatalf("错误信息应当透传 shell 的错误，实际: %v", err)
	}
}

var errShell = &shellError{}

type shellError struct{}

func (e *shellError) Error() string { return "shell 炸了" }
