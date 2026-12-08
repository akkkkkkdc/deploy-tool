package main

import (
	"strings"
	"testing"
)

// TestValidateBranchName 选分支时的名校验。
//
// 关键三条：
//   - 空串合法（= 跟随本地当前分支）；
//   - 本地真有的分支才让选（打错分支上线是很疼的事）；
//   - 带路径穿越特征的分支名必须挡住 —— 分支名会被拼进 git 命令。
func TestValidateBranchName(t *testing.T) {
	dir := newBranchRepo(t)

	// 空串 —— 跟随本地当前分支。
	if err := validateBranchName(dir, ""); err != nil {
		t.Fatalf("空串应当合法：%v", err)
	}
	// 本地真有的分支。
	for _, ok := range []string{"main", "feature"} {
		if err := validateBranchName(dir, ok); err != nil {
			t.Fatalf("分支 %q 应当合法：%v", ok, err)
		}
	}

	// 不存在的分支 —— 要拦下来。
	err := validateBranchName(dir, "no-such-branch")
	if err == nil {
		t.Fatal("不存在的分支应当报错")
	}
	if !strings.Contains(err.Error(), "no-such-branch") {
		t.Fatalf("报错里应当带上分支名：%v", err)
	}

	// 路径穿越 / Windows 路径 —— 分支名会拼进 git 命令，必须挡住。
	for _, bad := range []string{"..", "a..b", `C:\evil`, `..\..\etc`, "feature\\x"} {
		if err := validateBranchName(dir, bad); err == nil {
			t.Fatalf("分支名 %q 应当被拒绝", bad)
		}
	}

	// 不是仓库 —— 选不了分支，但要说清楚为什么。
	err = validateBranchName(t.TempDir(), "main")
	if err == nil {
		t.Fatal("不是仓库时应当报错")
	}
	if err.Error() == "" {
		t.Fatal("报错不能是空串")
	}

	// 空路径 —— 不能去进程 CWD 里找分支（那不是用户的仓库）。
	if err := validateBranchName("", "main"); err == nil {
		t.Fatal("空路径时应当报错")
	}
}

// TestValidateBranchNameTrims 名字前后带空格时按去掉空格后的名字校验。
func TestValidateBranchNameTrims(t *testing.T) {
	dir := newBranchRepo(t)
	if err := validateBranchName(dir, "  feature  "); err != nil {
		t.Fatalf("首尾空格应当被忽略：%v", err)
	}
}
