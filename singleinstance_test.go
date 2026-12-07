//go:build windows

package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestWindowClassPrefixMatches 扫描已有窗口用的前缀，必须真的能匹配本进程的窗口类名。
//
// 前缀写错的后果很隐蔽：互斥量照样拦住第二个实例，但找不到窗口可叫到前台，
// 用户双击两下之后什么反应都没有，会以为程序打不开。
func TestWindowClassPrefixMatches(t *testing.T) {
	if !strings.HasPrefix(windowClassName, windowClassPrefix) {
		t.Fatalf("windowClassName=%q 不是以 %q 开头", windowClassName, windowClassPrefix)
	}
	if !isOurWindowClass(windowClassName) {
		t.Fatalf("isOurWindowClass(%q) = false", windowClassName)
	}
	// 前缀带下划线，别的程序的窗口不该被误认。
	for _, name := range []string{"", "DeployToolWindow", "OtherAppWindow_1", "deploytoolwindow_1"} {
		if isOurWindowClass(name) {
			t.Fatalf("isOurWindowClass(%q) 误判成自己的窗口", name)
		}
	}
}

// TestInstanceMutexDetectsSecond 同一个名字第二次获取必须判定为"已被占"。
//
// 用进程专属的名字，免得和正在运行的真实实例撞车。
func TestInstanceMutexDetectsSecond(t *testing.T) {
	name := `Local\DeployToolTest_` + strconv.Itoa(os.Getpid())

	h1, taken := acquireInstanceMutex(name)
	if taken {
		t.Fatal("第一次获取就被判定为已存在")
	}
	if h1 == 0 {
		t.Fatal("第一次获取没拿到句柄")
	}

	_, taken2 := acquireInstanceMutex(name)
	if !taken2 {
		t.Fatal("第二次获取没被判定为已存在 —— 单实例拦不住第二个进程")
	}

	// 第一个句柄关掉（等于第一个实例退出）之后，名字应该重新可占。
	procCloseHandle.Call(h1)
	h3, taken3 := acquireInstanceMutex(name)
	if taken3 {
		t.Fatal("释放之后还判定为已存在 —— 第一个实例退出后软件会打不开")
	}
	if h3 == 0 {
		t.Fatal("释放之后重新获取没拿到句柄")
	}
	procCloseHandle.Call(h3)
}
